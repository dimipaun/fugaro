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
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/image"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/report"
	"github.com/dimipaun/fugaro/internal/task"
)

func newImageCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "image", Short: "Build and inspect a workflow's derived container image"}
	cmd.AddCommand(newImageBuildCmd(), newImageRenderCmd(), newImageSelftestCmd(), newImageGitCredentialCmd(),
		newImageGateCmd(), newImageRecordCmd(), newImageCheckCmd(), newImageStatusCmd(), newImageRefreshCmd(),
		newImageLsCmd(), newImageAddCmd(), newImageRmCmd(), newImagePromoteCmd(), newImageSurveyCmd(), newImageMapCmd(),
		newImagePruneCmd())
	return cmd
}

// newImageSelftestCmd is `fugaro image selftest`: it reads a
// image.SelftestSpec as JSON on stdin, runs image.Selftest in the current
// environment (the image itself), and prints the resulting image.Report as
// JSON on stdout. It is hidden because `fugaro image build --local` is the
// only intended caller, running it inside the freshly built image.
func newImageSelftestCmd() *cobra.Command {
	return &cobra.Command{
		Use:    "selftest",
		Short:  "Smoke-test the image this runs in (used by image build --local)",
		Hidden: true,
		Args:   cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var spec image.SelftestSpec
			// The spec is written by the fugaro that rendered it — `fugaro
			// image render` in a build, or the submitter of a catalog build —
			// and read here by the candidate image's own fugaro, which may be
			// an older release than the writer: a key this reader does not
			// know is skipped, never a whole spec refused (CLAUDE.md,
			// "Independent components ignore what they do not know").
			if err := json.NewDecoder(cmd.InOrStdin()).Decode(&spec); err != nil {
				return fmt.Errorf("reading the selftest spec from stdin: %w", err)
			}
			rep := image.Selftest(cmd.Context(), spec, cmd.ErrOrStderr())
			if err := json.NewEncoder(cmd.OutOrStdout()).Encode(rep); err != nil {
				return err
			}
			if !rep.Passed {
				return &ExitError{Code: ExitUserError, Err: errors.New("smoke test failed")}
			}
			return nil
		},
	}
}

type imageBuildOptions struct {
	cloud cloudOptions
	// lc is the installation the build acts on, for a caller that has already
	// resolved and announced one: the build then reads no project of its own
	// out of the flags, the environment and the working directory's checkout
	// (openBuildCloud). `fugaro apply` hands its own in — it runs the catalog
	// build as one of its steps, and its selection is checkout-blind
	// (settingsAimedSelection), so a build left to select for itself would read
	// the checkout's project, build that project's catalog and lease it against
	// that installation's budget while this run cleared the aimed project's
	// entry as answered (D1577). Nil is this package's own selection.
	lc *localcfg.Config
	// run is the step run a build prints its steps through and files its log
	// under, when the command that calls it already has one: `fugaro apply`
	// runs the catalog build as one of its own steps, so the build's lines
	// belong to that run's account and its one log rather than to a second
	// `image-build` log opened beside it (D1352, D1354). Nil is this package's
	// own: the build opens its own run when its first entry proceeds.
	run                                 *stepRun
	repo, workflow, base, tag, platform string
	// ref pins the git ref a catalog entry's source repository is read at
	// (D3811): the entry's default branch is what a build from anywhere reads
	// when it names none, and this is the one other ref it may name. It applies
	// to a catalog entry's source alone -- the per-workflow path clones the
	// checkout's base branch and reads no ref -- and "" is the default branch.
	ref                            string
	local, noSmoke, noWait, asJSON bool
	// submitted, when set, is called with the Cloud Build's ID as soon as the
	// submission is out and before anything waits for it: `fugaro update`'s
	// images stage holds the entry's build lease and names the build in it, so
	// a machine waiting on the same entry can tell a build that is running
	// from a lease whose holder is gone (UP2, D3465). It is best-effort — the
	// build is out either way, and the build is what the caller asked for —
	// and a caller that sets it reports a failure itself.
	submitted func(buildID string)
}

// repoImagesRemovedRefusal is what every command that would build, refresh or
// check a repository's own image answers now that the per-repository image
// commands are gone (job-model IM5; D1190, D1199, D1200). It is a refusal, not
// the exit-0 notice D1900's door printed: the command no longer does what its
// name says, and a script that runs one has to stop rather than carry on as if
// it had. It names the forward path, which is the half a person needs: the
// catalog entry a workflow points at with image_name:, written by `fugaro
// image add`.
const repoImagesRemovedRefusal = "repo-level images are gone: a workflow's image is a catalog entry, named by image_name: and written by fugaro image add"

// repoImagesRemoved is that answer, as the refusal it is.
func repoImagesRemoved() error { return userErr("%s", repoImagesRemovedRefusal) }

// repoImagesCheckJobNotice is what the repository's daily check job answers now
// that the per-repository image commands are gone (job-model IM5). It is the
// exit-0 notice D1900 printed, not the refusal the commands a person runs get:
// the job is still deployed on a cloud that ran the repository's own image
// (check.tf deploys it while the repository does) and Cloud Scheduler starts it
// on a schedule, so a non-zero exit would fail every daily execution and send
// the owner the check-job alert. It names the forward path, so a reader of the
// job's log sees where a repository's image lives now.
const repoImagesCheckJobNotice = "the repository's image check job is gone: a workflow's image is a catalog entry, named by image_name: and written by fugaro image add"

// repoImagesCheckJobGone is that notice, printed.
func repoImagesCheckJobGone(w io.Writer) error {
	fmt.Fprintln(w, repoImagesCheckJobNotice)
	return nil
}

// repoImagesOff is D1900's ruling as the door this package's commands read,
// narrowed by job-model IM5 to the commands a person runs: the local and the
// per-workflow arms of fugaro image build, the fallthrough that builds one in a
// project with no catalog, the local check, and the refresh command all answer
// the refusal above instead, while the repository's deployed check job answers
// the exit-0 notice (a scheduled execution must not fail). It does NOT gate the
// steps a Cloud Build runs --
// render, gate, record, git-credential, selftest -- because `fugaro update`
// still converges a release-behind installation with the derived build's own
// machinery (O4 b) and the HARD RULE says one update is the whole upgrade. The
// tests of that machinery clear this, so the code the ruling keeps stays
// exercised rather than rotting behind a door nobody opens.
var repoImagesOff = true

// newImagePromoteCmd is `fugaro image promote` after job-model IM5 (D1192):
// the command's work is gone with the others, and this is what remains of it —
// the name, so a script that runs it is refused rather than answered with
// "unknown command", and the help the generated reference carries. It refuses
// with the forward path, an entry written by `fugaro image add` and named by a
// workflow's image_name:. R7 owns re-writing the surfaces this help still
// describes.
func newImagePromoteCmd() *cobra.Command {
	var o cloudOptions
	cmd := &cobra.Command{
		Use:   "promote <repo> [name]",
		Short: "Copy a repository's image definition into the catalog and point the repository at it",
		Long: "Read the repository's existing image definition, write it into the project's\n" +
			"image catalog as an entry, and point the repository's workflow at that entry\n" +
			"(image_name:), in the checkout you are in. Run it from the repository's own\n" +
			"checkout; the entry is named [name], else the repository's name.\n\n" +
			"Nothing is converted on its own: a repository's image: block or dockerfile:\n" +
			"keeps working untouched until this command is run for it, and fugaro update\n" +
			"never runs it. A definition taken from the workflow's image: block is\n" +
			"rendered and held in the entry (source: inline); a dockerfile: path stays a\n" +
			"pointer at that file (source: dockerfile), so the entry follows it.\n\n" +
			"The change to fugaro.yaml is a file in your working tree, not a commit: it is\n" +
			"yours to review and commit beside whatever else the same change carries.\n\n" +
			"This promote is not the promote step of a Cloud Build (images/derived/\n" +
			"cloudbuild.yaml): that step moves a build's latest tag onto the image it\n" +
			"just built, and this command copies a definition into the catalog. The two\n" +
			"share the word and nothing else.",
		Args: cobra.RangeArgs(1, 2),
		RunE: func(cmd *cobra.Command, _ []string) error {
			return repoImagesRemoved()
		},
	}
	addCloudFlags(cmd, &o)
	return cmd
}

func newImageBuildCmd() *cobra.Command {
	var o imageBuildOptions
	cmd := &cobra.Command{
		Use:   "build [name]",
		Short: "Build a catalog entry's image with Cloud Build, or the workflow's derived image; --local builds the derived one with local Docker",
		Long: "Build an image with Cloud Build.\n\n" +
			"With an image catalog published (fugaro image ls lists its entries), it\n" +
			"submits the catalog entry you name, or every entry of this checkout's\n" +
			"catalog — one whose Dockerfile is another repository's is passed over.\n" +
			"An entry whose source is a Dockerfile or an inline definition is built:\n" +
			"the definition is copied into the project's bucket, the build reads that\n" +
			"one object, mounts the workflow's secrets as file secrets, smoke-tests\n" +
			"the candidate without network and promotes it into the installation's\n" +
			"shared registry with a content tag naming the definition it built. An\n" +
			"entry whose source is a prebuilt image is not built: its run is the\n" +
			"smoke of that reference against the runtime contract alone, and the\n" +
			"record it writes is what fugaro doctor reads back — --no-smoke has\n" +
			"nothing to leave out of it. Run it from the checkout of the entry's own\n" +
			"repository: the build account, the provider credential and the secrets\n" +
			"are that repository's.\n\n" +
			"Without a catalog — or with --workflow, which selects the per-workflow\n" +
			"case — Cloud Build builds the workflow's derived image from the\n" +
			"repository's base branch as the repository's build account (cloning with\n" +
			"its bitbucket-token, or a read-only token its GitHub App mints) and\n" +
			"pushes it to the repository's own registry, which fugaro update\n" +
			"creates. It pushes a candidate, smoke-tests it without network, and only\n" +
			"then points latest at it and records what it was built from, unless a\n" +
			"newer build is already recorded. Run it from the repository's checkout:\n" +
			"the checkout's fugaro.yaml and origin say what to build.\n\n" +
			"A Cloud Build is billable, so it asks nothing: the build's estimated cost\n" +
			"is reserved against the project's budget before it is submitted, the way a\n" +
			"run's is, and a build no cap has room for is refused with the cap, what the\n" +
			"day counts and the one command that raises it (fugaro budget show says what\n" +
			"the project holds). A CLI that died mid-build leaves its reservation open\n" +
			"and the next build gives it back. Pricing an image comes from the Cloud\n" +
			"Billing catalog, and a build whose price cannot be read is submitted\n" +
			"uncounted, after one line that says so.\n" +
			"An installation whose project config sets no budget.rtdb_url has no budget\n" +
			"backend and no lease to take: its builds are submitted uncounted, and\n" +
			"fugaro update --firebase-project in the checkout adds the backend.\n" +
			"--local builds with your own Docker and costs nothing in the cloud.",
		Args: cobra.MaximumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			name := ""
			if len(args) > 0 {
				name = args[0]
			}
			return runImageBuild(cmd, name, o)
		},
	}
	f := cmd.Flags()
	f.BoolVar(&o.local, "local", false, "build with the local Docker daemon from the checkout you are in")
	f.StringVar(&o.repo, "repo", "", "owner/name (or a path inside its checkout) of the repository to build with Cloud Build (default: the checkout's origin, which it must match)")
	f.StringVar(&o.workflow, "workflow", "", "workflow to build; optional when fugaro.yaml defines one")
	f.StringVar(&o.ref, "ref", "", "git ref (branch or tag) of the entry's source repository to read the entry at (default: its default branch)")
	f.StringVar(&o.base, "base", "", "base image (default: for a Cloud Build build the local config's base_images entry for the workflow's base, else the published fugaro-base matching this fugaro version)")
	f.StringVar(&o.tag, "tag", "", "tag for the built image (default fugaro-<dir>-<workflow>:local)")
	f.StringVar(&o.platform, "platform", "linux/amd64", "image platform; Cloud Run runs linux/amd64")
	f.BoolVar(&o.noSmoke, "no-smoke", false, "skip the smoke test of the built image (on Cloud Build, latest is then promoted unsmoked)")
	f.BoolVar(&o.noWait, "no-wait", false, "submit the Cloud Build build and return without waiting for it")
	f.BoolVar(&o.asJSON, "json", false, "print machine-readable output (--local only: a Cloud Build reports itself as text)")
	addCloudFlags(cmd, &o.cloud)
	return cmd
}

func runImageBuild(cmd *cobra.Command, name string, o imageBuildOptions) error {
	if o.local {
		if name != "" {
			return &ExitError{Code: ExitUserError, Err: errors.New("a catalog entry is built by Cloud Build; --local builds the derived image of the workflow you are in")}
		}
		if o.ref != "" {
			return refWithoutASource()
		}
		if repoImagesOff {
			return repoImagesRemoved()
		}
		return runImageBuildLocal(cmd, o)
	}
	// --json is the local build's report, which is the only build whose
	// progress this command reads itself. Refused before anything in the
	// cloud is touched, so a script that asked for JSON never gets a text
	// report it would parse as one.
	if o.asJSON {
		return userErr("--json prints the local build's report: run fugaro image build --local --json, or drop --json (a Cloud Build reports its status as text)")
	}
	// --workflow selects the per-workflow case, which a catalog entry's name
	// is not: one command names one image (D1144).
	if o.workflow != "" {
		if name != "" {
			return &ExitError{Code: ExitUserError, Err: errors.New("--workflow names a workflow's derived image and a positional name names a catalog entry: give one of them, not both")}
		}
		if o.ref != "" {
			return refWithoutASource()
		}
		if repoImagesOff {
			return repoImagesRemoved()
		}
		return runImageBuildCloud(cmd, o)
	}
	return runImageBuildCatalogOrDerived(cmd, name, o)
}

// refWithoutASource is what --ref answers where the build reads no catalog
// entry's source: --local builds the checkout's derived image with Docker, and
// --workflow selects the per-workflow Cloud Build, whose clone reads the
// checkout's base branch and nothing else. Both read no entry at all, so a ref
// given with either pins nothing and is refused rather than ignored.
func refWithoutASource() error {
	return userErr("--ref pins the git ref a catalog entry's source is read at, and this build reads no catalog source: drop --ref")
}

// runImageBuildLocal builds the derived image of the workflow the checkout
// declares with the local Docker daemon.
func runImageBuildLocal(cmd *cobra.Command, o imageBuildOptions) error {
	ctx := cmd.Context()
	if o.repo != "" {
		return &ExitError{Code: ExitUserError, Err: errors.New("--repo applies to Cloud Build; --local builds the checkout you are in")}
	}
	root, cfg, name, err := loadCheckout(ctx, o.workflow)
	if err != nil {
		return err
	}
	base := o.base
	if base == "" {
		if base, err = image.BaseRef(Version); err != nil {
			return &ExitError{Code: ExitUserError, Err: err}
		}
	}
	tag := o.tag
	if tag == "" {
		tag = image.DefaultTag(root, name)
	}
	if err := image.DockerAvailable(ctx, nil); err != nil {
		return &ExitError{Code: ExitUserError, Err: err}
	}
	// Docker's own output is a raw stream, so it goes to the run's log and
	// never to the terminal (D3438): what a person reads is the build's report
	// on stdout, and the log the failure names below is where the rest is.
	rep, sink := reporterFor(cmd, "image-build", nil)
	if sink != nil {
		defer func() { _ = sink.Close() }()
	}
	res, buildErr := image.BuildLocal(ctx, image.LocalOptions{
		Root: root, Config: cfg, Workflow: name, Base: base, Tag: tag, Platform: o.platform,
		Version: Version, Smoke: !o.noSmoke, Env: os.Environ(), Log: rep.Log(),
	})
	if buildErr != nil {
		res.Error = buildErr.Error()
	}
	if err := printImageResult(cmd.OutOrStdout(), res, o.asJSON); err != nil {
		return err
	}
	switch {
	case buildErr != nil:
		return &ExitError{Code: ExitUserError, Err: buildLogErr(buildErr, sink)}
	case res.Smoke != nil && !res.Smoke.Passed:
		return &ExitError{Code: ExitUserError, Err: fmt.Errorf("%s built, but its smoke test failed", res.Image)}
	}
	return nil
}

// buildLogErr names the run's log under a failed local build: docker's own
// output is in it and on no screen (D3438), so the failure has to say where,
// or the message points at nothing.
func buildLogErr(err error, sink report.Sink) error {
	if sink == nil || sink.Path() == "" {
		return err
	}
	return fmt.Errorf("%w (the log is %s)", err, sink.Path())
}

// openBuildCloud is the installation a build acts on: the one the caller
// resolved and handed in (o.lc), else one selected from the flags, the
// environment and the working directory's checkout (openCloud). Both arms end
// at openCloudFor, which is what reads the installation's own records and
// answers for its name, so the only difference is where the config came from.
func openBuildCloud(ctx context.Context, o imageBuildOptions) (*cloudEnv, error) {
	if o.lc != nil {
		return openCloudFor(ctx, o.lc)
	}
	return openCloud(ctx, o.cloud)
}

// runImageBuildCloud submits the derived-image build of the checkout's
// repository and workflow to Cloud Build and, unless --no-wait, waits for
// it. The build clones the base branch itself; only the checkout's
// fugaro.yaml and origin are read here.
func runImageBuildCloud(cmd *cobra.Command, o imageBuildOptions) error {
	ctx := cmd.Context()
	if err := refuseHTTP2Debug(os.Getenv); err != nil {
		return err
	}
	env, err := openBuildCloud(ctx, o)
	if err != nil {
		return err
	}
	defer env.Close()
	lc := env.lc
	for _, w := range lc.Warnings() {
		fmt.Fprintf(cmd.ErrOrStderr(), "fugaro: warning: %s\n", w)
	}
	_, rf, name, err := loadCheckoutWorkflow(ctx, o.workflow, lc, layerOptions{})
	if err != nil {
		return err
	}
	cfg := rf.Cfg
	origin, err := originRepo(ctx)
	if err != nil {
		return err
	}
	repo := o.repo
	if repo, err = repoArg(ctx, o.cloud, repo); err != nil {
		return err
	}
	if repo == "" {
		repo = origin
	}
	if a, err1 := task.CanonicalRepo(origin); err1 != nil {
		return userErr("%v", err1)
	} else if b, err2 := task.CanonicalRepo(repo); err2 != nil {
		return userErr("%v", err2)
	} else if a != b {
		return userErr("--repo %s is not this checkout's origin (%s); run from %s's checkout", repo, origin, repo)
	}
	repoURL, err := originURL(ctx)
	if err != nil {
		return err
	}
	base := o.base
	if base == "" {
		base = lc.BaseImage(cfg.Workflows[name].BaseKind())
	}
	if base == "" {
		if base, err = image.BaseRef(Version); err != nil {
			return userErr("%v", err)
		}
	}
	// The base image reaches the build's FROM line as it stands, so a
	// reference under the installation's remote (pull-through) repository
	// that is not a pin this tool wrote is refused here, not taken as the
	// operator's own image: the proxy serves all of ghcr.io, and every job
	// of this repository would pull whatever that path's owner publishes.
	// The same goes for every other kind's entry, which goes into the
	// repository's spec beside it (design §3.6, §10.7).
	host, err := infra.RegistryHost(lc)
	if err != nil {
		return userErr("%v", err)
	}
	kind := cfg.Workflows[name].BaseKind()
	for _, k := range slices.Sorted(maps.Keys(lc.BaseImages)) {
		if foreignProxyRef(lc.BaseImages[k], host, k, baseOwner(lc)) {
			return foreignProxyRefusal("the base image for "+k, lc.BaseImages[k], host, k, baseOwner(lc))
		}
	}
	if foreignProxyRef(base, host, kind, baseOwner(lc)) {
		return foreignProxyRefusal("the base image for "+kind, base, host, kind, baseOwner(lc))
	}
	// Every name comes from the repository's spec, as fugaro update
	// creates them: the build account, the registry (refused when its host
	// names another GCP project than the config's own) and the provider
	// credential. The spec's check job needs a base image, which this
	// build doesn't use; the one the build uses stands in for a kind the
	// local config has none for.
	specLC := *lc
	specLC.BaseImages = maps.Clone(lc.BaseImages)
	if specLC.BaseImages == nil {
		specLC.BaseImages = map[string]string{}
	}
	for _, w := range cfg.Workflows {
		kind := w.BaseKind()
		specLC.BaseImages[kind] = cmp.Or(specLC.BaseImages[kind], base)
	}
	rs, err := infra.Repo(infra.Inputs{LC: &specLC, Repo: repo, Cfg: cfg, FileSetsBaseBranch: fileSetsBaseBranch(rf), RepoURL: repoURL})
	if err != nil {
		return userErr("%v", err)
	}
	if note := buildRecordNote(lc); note != "" {
		fmt.Fprintf(cmd.ErrOrStderr(), "fugaro: warning: %s\n", note)
	}
	// A repository the credentials service serves names no secret at all
	// (B4.9, D2076): its build account holds no accessor to check this ID
	// against and the request mounts none of them, so the resolution — and the
	// grant check it makes, which would refuse a build that is exactly the one
	// the flip exists to serve — is the unserved builds' own.
	serviceURL, err := buildServiceURL(lc, repo, rs.BuildMountsServed())
	if err != nil {
		return err
	}
	gitID := ""
	if serviceURL == "" {
		// The provider credential's ID as live state resolves it, checked
		// against what this repository's build account is actually granted
		// (B1): a build submitted with an ID that account may not read fails
		// its clone at the build's end, long after it was billed.
		if gitID, err = gitSecretID(ctx, lc, rs, nodePolicy(ctx, &env.policy, lc), "the image build of "+rs.Name); err != nil {
			return err
		}
	}
	spec, err := cloudBuildSpec(rs, cfg, name, base, lc.Build.MachineType, lc.RecordBucketURL(), gitID)
	if err != nil {
		return err
	}
	spec.CredentialsServiceURL = serviceURL
	if err := refuseServedOnOldBase(base, serviceURL); err != nil {
		return err
	}
	spec.NoSmoke = o.noSmoke
	b, err := gcp.NewBuilder(ctx, env.gcp, lc.BuildRegion())
	if err != nil {
		return remote(err)
	}
	// A push to a missing registry would fail only at the build's end. An
	// operator who may submit builds need not be able to read the
	// registry: then the build goes ahead, and a missing registry fails it.
	switch exists, err := b.RegistryExists(ctx, rs.RegistryPath); {
	case errors.Is(err, gcp.ErrRegistryUnchecked):
		fmt.Fprintf(cmd.ErrOrStderr(), "fugaro: warning: could not check that the image registry %s exists (%s); submitting the build anyway: if the registry is missing, the build fails when it pushes\n", rs.RegistryPath, oneLine(err.Error()))
	case err != nil:
		return remote(err)
	case !exists:
		return userErr("project %s has no image registry %s for %s yet, so the build would have nowhere to push. fugaro update creates it: run that from this checkout first", lc.GCPProject, rs.RegistryPath, repo)
	}
	// The lease is taken for THIS build: the repository it is charged to (repo,
	// the name the refusal and `fugaro budget set` name) and the slug its cap
	// and its day counter live under.
	lease, err := openBuildLease(ctx, cmd.ErrOrStderr(), lc, repo, rs.Slug, nil, &buildPricerCache{})
	if err != nil {
		return err
	}
	// This command's run: the reporter, its log under this command's own name
	// (D1352), and the one step this build is. All of it opens after the
	// lease above, so a build nobody can confirm — an agent's session, a
	// pipe, --json — and one the person declined keeps no log, not even an
	// empty one (D1354), and no frame is ever drawn over the typed name (G1).
	sr := stepRunFor(cmd, "image-build", cmd.OutOrStdout())
	defer sr.close()
	step := sr.rep.Step(name)
	// The build's own progress is the run's output (D1352, D1354): the log
	// always and the terminal under --verbose, so the default view is the step
	// line alone; a run whose log could not be opened keeps printing it where
	// it always did (G5, G8).
	w := streamOut(sr.rep, sr.log, cmd.ErrOrStderr())
	// The banner is not that progress but the line T4 left where the typed
	// confirmation stood: what this command is about to bill for, said before it
	// submits. So the screen keeps it whatever session is running, and the log
	// keeps it beside everything else the run said (D1352), which is sayThrough:
	// a person's own line, with the spinner taken down around the write (G1).
	fmt.Fprintf(sayThrough(sr.rep, cmd.ErrOrStderr()), "fugaro: %s\n", cloudBuildBanner(repo, name, lc.Build.MachineType, rs.BuildServiceAccountEmail, rs.RegistryPath))
	// Writes the repository's copy of the project layer only now, after the
	// lease above: like the converge's own buildImages/submitAndWait, a build
	// this command does not submit — refused by a cap, unpriceable — must
	// leave no trace in the bucket. A submission that fails from here on
	// gives the reservation back, because nothing of it was billed.
	if cfg.Layer != nil {
		rb, err := env.recordBucket(ctx)
		if err != nil {
			return failStep(sr.rep, step, withLease(remote(err), lease.release(ctx)))
		}
		if spec.ProjectLayerSHA256, err = prepareLayerCopy(ctx, rb, rs.Slug, cfg.Layer, base); err != nil {
			return failStep(sr.rep, step, withLease(err, lease.release(ctx)))
		}
	}
	res, err := b.Submit(ctx, spec)
	switch {
	case errors.Is(err, gcp.ErrBadBuildSpec):
		return failStep(sr.rep, step, withLease(userErr("%v", err), lease.release(ctx)))
	case err != nil:
		return failStep(sr.rep, step, withLease(remote(err), lease.release(ctx)))
	}
	// Recorded before it is waited for: a build that fails where its own record
	// step never runs is one fugaro can still name (buildrecord.go).
	rec := submittedBuild(lc, repo, name, base, res)
	warnBuildRecord(cmd.ErrOrStderr(), recordBuild(ctx, lc, rs.Slug, name, rec), res.LogURL)
	// The sentence this command has always printed on stdout is the step's own
	// line now: one line per step, on the screen and in the log.
	if o.noWait {
		submitted := fmt.Sprintf("submitted Cloud Build build %s of %s; log: %s", oneLine(res.ID), oneLine(res.Image), oneLine(res.LogURL))
		// The settle is this run's last act on the unwatched arm, and it is the
		// sentence above that fails with it: nothing waited for this build, so
		// it is running and billing from here on, and a run that could not
		// record what it reserved is the last place that knows which build it is
		// (G8 — the context of the failure, not a "Done" the command did not do).
		if err := lease.settle(ctx, false); err != nil {
			return failStep(sr.rep, step, err, submitted)
		}
		step.Done(submitted)
		return nil
	}
	fmt.Fprintf(w, "fugaro: Cloud Build build %s of %s submitted; log: %s\n", oneLine(res.ID), oneLine(res.Image), oneLine(res.LogURL))
	done, waitErr := b.Wait(ctx, res.ID, 0)
	if done.Image == "" {
		done.Image = res.Image
	}
	if done.LogURL == "" {
		done.LogURL = res.LogURL
	}
	res = done
	// The wait's answer is written only when it really saw the end: a build
	// nobody watched is not one that succeeded (imagecheck.Build.Status).
	if gcp.TerminalStatus(res.Status) {
		warnBuildRecord(cmd.ErrOrStderr(), recordBuild(ctx, lc, rs.Slug, name, endedBuild(rec, res)), res.LogURL)
	}
	if waitErr != nil {
		waitErr = remote(waitErr)
	}
	// Settled before the step is failed or done: an unrecorded spend is the
	// error the person sees, and the account never ends on a "Done" it contradicts.
	if err := lease.settle(ctx, gcp.TerminalStatus(res.Status)); err != nil {
		return failStep(sr.rep, step, withLease(waitErr, err))
	}
	if waitErr != nil {
		return failStep(sr.rep, step, waitErr)
	}
	if res.Digest == "" {
		// SUCCESS covers the promotion, so the tag is there; only the
		// digest report is missing.
		step.Done(fmt.Sprintf("built %s, digest unknown: Cloud Build reported no pushed image (Cloud Build build %s)", oneLine(res.Image), oneLine(res.ID)))
		return nil
	}
	if res.Superseded {
		step.Done(fmt.Sprintf("built %s@%s (Cloud Build build %s), but a newer build is already recorded, so latest and the record stay as they were",
			oneLine(res.Image), oneLine(res.Digest), oneLine(res.ID)))
		return nil
	}
	step.Done(fmt.Sprintf("built %s@%s (Cloud Build build %s)", oneLine(strings.TrimSuffix(res.Image, ":latest")), oneLine(res.Digest), oneLine(res.ID)))
	return nil
}

// cloudBuildBanner is what a Cloud Build does, said before it is submitted:
// the one text fugaro image build and the converge's first build share.
func cloudBuildBanner(repo, workflow, machineType, account, registry string) string {
	return fmt.Sprintf("submits a Cloud Build for %s/%s on %s, as %s (billable per build-minute: a 13-minute build on E2_HIGHCPU_8 is about $0.21); it builds, smoke-tests and promotes the image into %s and records it",
		repo, workflow, machineType, account, registry)
}

// buildRecordNote is a warning when bucket_url names a bucket other than
// the runs bucket, where a build always records its image (the only one
// its account may write), or "".
func buildRecordNote(lc *localcfg.Config) string {
	rec := lc.RecordBucketURL()
	switch {
	case lc.Bucket == "" || lc.Bucket == rec:
		return ""
	case recordReadURL(lc) == rec:
		return fmt.Sprintf("the build records its image in the runs bucket %s (the only bucket its account may write), not in bucket_url %s; ls and image status read it there", rec, lc.Bucket)
	}
	return fmt.Sprintf("the build records its image in the runs bucket %s (the only bucket its account may write), but ls and image status read bucket_url %s, so they won't see it", rec, lc.Bucket)
}

// buildServiceURL is the credentials service a build of repository repo has to
// fetch its credentials from (B4.9, the S4 flip; D2076, D2077), and "" for a
// build that holds them itself: an installation that deploys no service, and a
// repository the switch holds off, whose build account keeps every accessor
// and whose request keeps every mount (G9, D147). plan is whether the spec this
// build is submitted against says the service serves it
// (RepoSpec.BuildMountsServed), and err is the refusal for the one state a
// build cannot be submitted in.
//
// Which repositories the switch serves is answered here, and never derived a
// second time: a build that judged the switch for itself — on this machine's
// budget.mode, or on an exact repos.<name> key — would submit a request naming
// the secrets a root whose accessors are already gone cannot read, which Cloud
// Build refuses, and the two ways it could be wrong are the two ways the
// converge's own build would then fail.
//
// The two answers a build can be judged on are the plan this run is about to
// apply (plan, the converge's own spec) and the root that is applied today, as
// this machine records it — the installation's published block plus the record
// of that root's last apply, which is the plan's own answer to the switch
// written back by the apply that made it (localcfg.Repo.CredentialsServiceOn,
// init_credentials' recordCredentialsServiceReady: "the one predicate, not a
// second copy of its conjunction"). Either one being on is enough, and the
// wider answer is the deliberate one: both are written by a state in which the
// build account holds no accessor on the git credential or on the workflow's
// own build secrets, so a request that named one of them is the request D2077
// is about. The launch decides its job's address the same way and for the same
// reason (credentialsServiceLaunchEnv, D143).
//
// The record is what answers for fugaro image build and the image refresh:
// their spec is built from the checkout and carries no installation outputs
// (buildSecrets' own note), so its own answer is off whatever the root was
// applied with.
//
// The address is the installation's published one, and never a value of this
// process's environment (configuredCredentialsServiceURL). A served repository
// this config records no address for is a refusal and not a fallback: the
// root it builds against holds no accessor on the git credential any more, so
// a request submitted without the address would name no secret and no service
// and fail at its credential step, long after it was billed.
func buildServiceURL(lc *localcfg.Config, repo string, plan bool) (string, error) {
	// A root applied while the build class was served still records the
	// switch on; with the class withdrawn its build mounts again.
	if !config.BuildServesClass(config.BuildSecretClassBuild) {
		return "", nil
	}
	if !plan && !appliedBuildMountsServed(lc, repo) {
		return "", nil
	}
	if url := configuredCredentialsServiceURL(lc); url != "" {
		return url, nil
	}
	return "", userErr("repository %s reads its builds' credentials at the installation's credentials service, and this config records no address for it (credentials_service.url): its build account holds no accessor on the git credential any more, so a build submitted without the address would hold no credential at all. Run %s at the installation's own checkout — that records the service's address — and then run this again", repo, selfCommand()+" update")
}

// appliedBuildMountsServed is whether the repository's root is applied with the
// credentials service serving its BUILDS (B4.9): the installation's block this
// config holds, and the record of that root's last apply.
//
// The record is the plan's own answer to the switch, written by the apply that
// made it, and the published node's mode is inside it — which a build that read
// this machine's own budget.mode would get wrong for a repository the service
// serves (D2071). A repository whose entry says off, and one this config
// holds no entry for, are both repositories the service does not serve: an
// unswitched repository keeps every accessor and every mount (G9, D147).
//
// The entry is read through localcfg.RepoFor's canonical match, the one the
// plan reads it with: repos: is keyed by the name a person wrote, while a build
// is submitted for the repository this checkout's own origin answers.
func appliedBuildMountsServed(lc *localcfg.Config, repo string) bool {
	if lc == nil || lc.CredentialsService == nil {
		return false
	}
	_, ok := lc.RepoFor(repo)
	return ok
}

// cloudBuildSpec is the Cloud Build build of workflow name of the
// repository rs, from base, recording to bucket (gs://…, the local
// config's RecordBucketURL): the one spec fugaro image build, the
// converge's first build and the daily image check submit. gitSecretID is the
// secret the build's clone reads (rs.Secrets[ws.GitSecret] would be the
// repository's own copy, which Readiness may have resolved past: design
// docs/project-secrets/spec.md §5), never looked up here, and "" for a
// repository the credentials service serves, whose request names no secret
// (CredentialsServiceURL, which the caller sets).
func cloudBuildSpec(rs infra.RepoSpec, cfg *config.Config, name, base, machineType, bucket, gitSecretID string) (gcp.BuildSpec, error) {
	if _, ok := rs.Workflows[name]; !ok {
		return gcp.BuildSpec{}, userErr("fugaro.yaml has no workflow %q", name)
	}
	return gcp.BuildSpec{
		Slug: rs.Slug, GitProvider: rs.Provider, RepoURL: rs.RepoURL, BaseBranch: cmp.Or(rs.BaseBranch, "main"), Workflow: name, Base: base,
		Image:       gcp.ImageName(rs.RegistryPath, rs.Slug, name),
		GitSecretID: gitSecretID, GitUser: rs.GitUser, GitHubAppID: rs.GitHubAppID,
		ServiceAccount: rs.BuildServiceAccountEmail, MachineType: machineType,
		WorkflowSecrets:    buildSecrets(rs, name, cfg.Workflows[name].Secrets),
		Bucket:             bucket,
		ProjectLayerSHA256: layerSHAOf(cfg),
	}, nil
}

// buildSecrets are the workflow secrets a build of workflow name may read: one
// entry per secret declared for it that the workflow's own deployment mounts,
// and no entry at all for a name it does not.
//
// The mounts are the answer, and not the file's list, because D2313 makes the
// two differ in both directions. A repository-level secret whose own container
// holds no version has no mount — Readiness drops it, a secret_key_ref on a
// container with no version being a job Cloud Run refuses to create — and a
// build naming that container asks Cloud Build for a version no store may ever
// put there, which Cloud Build refuses: `fugaro update` would build the image
// of a repository the ruling says is brought up, fail every attempt, and take
// every later stage with it, after the apply has landed. A repository-level
// secret whose own container DOES hold a version keeps its mount, and its job
// reads the value — Readiness's version check comes before the ruling's branch
// — so a build that dropped it by the name's kind alone would build the image
// without a credential the job is using.
//
// MountSecretID is the container of a mount, resolved by the precedence the
// plan's own merge takes (the project's copy first, else the repository's
// own). The file's (slug, name) would be the
// repository's own for a name Readiness resolved to the project's copy, which
// is not the container the job mounts.
//
// A served repository's own secrets are the one exception, and it is the same
// answer read twice (B4.9, D2077): B3.8's dropVaultMounts takes them off the
// job of a switched repository, so they are in no mount of the spec this is
// read from, while the build still reads them — fetched from the credentials
// service at the credential step, under the names the spec answered for the
// module (WorkflowSpec.VaultSecretNames, the only place those names survive).
//
// The mounts are the deployment's answer, so what is read here has to be a
// spec Readiness produced, and only the converge's first image build is handed
// one (planRepo's spec, through offerBuilds to buildImages). Every other path
// that builds a workflow — `fugaro image build`, the daily check's rebuild and
// `fugaro update`'s image refresh — hands this a spec built from a file, and
// none of them has Readiness's. The check job runs as this repository's own
// build account, which holds an accessor on the secrets the repository mounts
// and nothing wider, where answering needs every
// declared name's versions, the containers' live policies, the jobs that exist
// and the project's grants; and the two commands read the checkout they were
// pointed at, because a command that ran the apply's discovery and its
// refusals would be making the apply's decision rather than building the
// workflow it was asked for. Such a spec mounts every name its workflow
// declares, resolved to the repository's own container, so a build of it names
// what the same command named before the ruling: a versionless name — one the
// project covers, or one D2313's door ignores — reaches the request, and Cloud
// Build refuses that build.
func buildSecrets(rs infra.RepoSpec, name string, declared []config.Secret) []gcp.BuildSecret {
	ws := rs.Workflows[name]
	reads := make(map[string]bool, len(ws.SecretEnv)+len(ws.VaultSecretNames))
	for _, logical := range ws.SecretEnv {
		reads[logical] = true
	}
	// A served repository's own build secrets are the second half of the same
	// answer (B4.9, D2077): the class list takes their mounts off the job
	// (B3.8's dropVaultMounts, which is why they are in neither SecretEnv nor
	// SecretIDs) and the build's credential step fetches them from the service
	// under the names the spec answered for the module
	// (WorkflowSpec.VaultSecretNames). A build that named none of them would
	// fetch none, and its build step would read no file secret at all.
	for _, logical := range ws.VaultSecretNames {
		reads[logical] = true
	}
	out := make([]gcp.BuildSecret, 0, len(declared))
	for _, s := range declared {
		if !reads[s.Name] {
			continue
		}
		if id := rs.MountSecretID(s.Name); id != "" {
			out = append(out, gcp.BuildSecret{Name: s.Name, Env: s.Env, ID: id})
		}
	}
	return out
}

// originURL is the checkout's origin as an https URL without credentials,
// which the Cloud Build clone uses.
func originURL(ctx context.Context) (string, error) {
	c := exec.CommandContext(ctx, "git", "remote", "get-url", "origin")
	c.WaitDelay = 5 * time.Second
	out, err := c.Output()
	if err != nil {
		return "", userErr("no origin remote in this checkout")
	}
	u := image.HTTPSOrigin(strings.TrimSpace(string(out)))
	if !strings.HasPrefix(u, "https://") {
		return "", userErr("origin %s has no https form for Cloud Build to clone", gcp.RedactURL(u))
	}
	return u, nil
}

func printImageResult(w io.Writer, res *image.LocalResult, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(res)
	}
	if res.Error != "" {
		return nil // main prints the error itself
	}
	source := res.Dockerfile
	if source == "generated" {
		source = "the generated Dockerfile"
	}
	fmt.Fprintf(w, "built %s from %s, FROM %s, commit %s, origin %s\n", oneLine(res.Image), oneLine(source), oneLine(res.Base), oneLine(res.Commit), oneLine(res.Origin))
	if res.Smoke == nil {
		return nil
	}
	for _, c := range res.Smoke.Checks {
		status := "ok  "
		if !c.OK {
			status = "FAIL"
		}
		fmt.Fprintf(w, "  %s %-16s %s\n", status, oneLine(c.Name), oneLine(c.Detail))
	}
	return nil
}

// imageKeyFlag is the dependency-set key flag the image build passes to render,
// named once so the flag the build template sets and the refusal that names it
// cannot drift apart.
const imageKeyFlag = "key"

func newImageRenderCmd() *cobra.Command {
	var workflow, cloudOutputs, layerBucket, layerSlug, layerSHA, key string
	cmd := &cobra.Command{
		Use:   "render",
		Short: "Print the Dockerfile that builds the workflow's derived image",
		Long: "Print the Dockerfile that builds the workflow's derived image.\n\n" +
			"Unlike other fugaro commands, this one has no --json form: its output\n" +
			"is the Dockerfile itself, not a report about one.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var o layerOptions
			if layerSHA != "" {
				data, err := readLayerCopy(cmd.Context(), layerBucket, layerSlug, layerSHA)
				if err != nil {
					return err
				}
				o = layerOptions{Data: data, Where: layerBucket + "/" + config.LayerCopyKey(layerSlug)}
			}
			o.Lenient = true
			lc := selectedProjectConfig(cmd.Context())
			root, rf, err := loadCheckoutResolved(cmd.Context(), "", lc, o)
			if err != nil {
				return err
			}
			cfg := rf.Cfg
			name, _, err := cfg.SelectWorkflow(workflow)
			if err != nil {
				return &ExitError{Code: ExitUserError, Err: err}
			}
			data, repoFile, err := image.Dockerfile(root, cfg, name, Version)
			if err != nil {
				return &ExitError{Code: ExitUserError, Err: err}
			}
			if repoFile != "" {
				fmt.Fprintf(cmd.ErrOrStderr(), "fugaro: workflow %s uses the repository Dockerfile %s\n", name, repoFile)
			}
			if cloudOutputs != "" {
				if err := writeCloudOutputs(cmd.Context(), root, lc, rf, name, cloudOutputs, key); err != nil {
					return err
				}
			}
			_, err = cmd.OutOrStdout().Write(data)
			return err
		},
	}
	cmd.Flags().StringVar(&workflow, "workflow", "", "workflow to render; optional when fugaro.yaml defines one")
	cmd.Flags().StringVar(&cloudOutputs, "cloud-outputs", "", "also write, into this directory, what the Cloud Build steps after render need (used by the image build)")
	_ = cmd.Flags().MarkHidden("cloud-outputs")
	cmd.Flags().StringVar(&layerBucket, "layer-bucket", "", "the runs bucket holding the repository's copy of the project layer (used by the image build)")
	cmd.Flags().StringVar(&layerSlug, "layer-slug", "", "the repository's storage slug (used by the image build)")
	cmd.Flags().StringVar(&layerSHA, "layer-sha256", "", "the project layer's sha256 the build was submitted with (used by the image build)")
	cmd.Flags().StringVar(&key, imageKeyFlag, "", "the normalised dependency-set key the operator's machine computed, which the record writes as it was given it (used by the image build)")
	for _, n := range []string{"layer-bucket", "layer-slug", "layer-sha256", imageKeyFlag} {
		_ = cmd.Flags().MarkHidden(n)
	}
	return cmd
}

// isDependencyKey reports whether key has the shape imagecheck.Key returns: the
// lower-case hex SHA-256 of the canonical dependency set (design
// docs/forge-authorship-images/shared-images.md §2.4).
func isDependencyKey(key string) bool {
	if len(key) != 64 {
		return false
	}
	for _, r := range key {
		if (r < '0' || r > '9') && (r < 'a' || r > 'f') {
			return false
		}
	}
	return true
}

// writeCloudOutputs writes, into dir, what the Cloud Build steps after
// render read: selftest.json (the smoke's spec, image.SpecForCloud),
// record.json (the build record's source side, which record completes),
// and source-commit and built-at (the image's labels).
//
// key is the normalised dependency-set key the operator's machine computed
// for this repository, which the build was submitted with; it is written into
// the record as it was given (D622) and never worked out here. The empty
// value is a build that was handed no key. A value that is not a key at all is
// refused rather than recorded: the record is what every later launch reads to
// choose the repository's image, and one carrying something that is not the
// operator's key would name an image no build made.
func writeCloudOutputs(ctx context.Context, root string, lc *localcfg.Config, rf resolvedFile, name, dir, key string) error {
	if key != "" && !isDependencyKey(key) {
		return &ExitError{Code: ExitUserError, Err: fmt.Errorf("--%s %q is not a 64-character lower-case hex dependency-set key", imageKeyFlag, key)}
	}
	cfg := rf.Cfg
	git := func(args ...string) (string, error) {
		c := exec.CommandContext(ctx, "git", append([]string{"-C", root}, args...)...)
		c.WaitDelay = 5 * time.Second
		out, err := c.Output()
		if err != nil {
			return "", fmt.Errorf("git %s: %w", strings.Join(args, " "), err)
		}
		return strings.TrimSpace(string(out)), nil
	}
	commit, err := git("rev-parse", "HEAD")
	if err != nil {
		return err
	}
	committed, err := git("show", "-s", "--format=%cI", "HEAD")
	if err != nil {
		return err
	}
	commitTime, err := time.Parse(time.RFC3339, committed)
	if err != nil {
		return fmt.Errorf("the commit time %q: %w", committed, err)
	}
	origin, err := git("remote", "get-url", "origin")
	if err != nil {
		return userErr("no origin remote in this checkout")
	}
	origin = image.HTTPSOrigin(origin)
	repo, ok := repoFromOrigin(origin)
	if !ok {
		return userErr("origin %s does not name owner/name", gcp.RedactURL(origin))
	}
	branch, err := git("symbolic-ref", "--short", "HEAD")
	if err != nil {
		// Detached, which is how the build's own clone of the base branch
		// lands: the branch this build was submitted for, resolved by the one
		// precedence every layer resolves a base branch through. The name is
		// what a reader of the record compares against the branch they asked
		// for, so it is the pull request's base branch and not the checkout's
		// or the file's own value (which Resolve fills the default in for).
		local, project := "", ""
		if lc != nil {
			local, project = lc.Repos[repo].BaseBranch, lc.BaseBranch
		}
		branch, _ = config.EffectiveBaseBranch(cfg.Git.BaseBranch, *fileSetsBaseBranch(rf), local, project)
	}
	// Git's own view of HEAD, as the check reads the branch: blob IDs of
	// what git stores, not of the checkout's bytes.
	tree, err := imagecheck.Open(ctx, root, "HEAD", nil)
	if err != nil {
		return err
	}
	keys, err := imagecheck.KeyFiles(cfg, name, tree)
	if err != nil {
		return userErr("%v", err)
	}
	configHash, err := imagecheck.ImageConfigHash(cfg, name, tree)
	if err != nil {
		return userErr("%v", err)
	}
	spec, err := image.SpecForCloud(cfg, name, commit, origin, true)
	if err != nil {
		return userErr("%v", err)
	}
	rec := imagecheck.Record{
		Version: imagecheck.RecordVersion, Repo: repo, Workflow: name, BuiltAt: time.Now().UTC().Truncate(time.Second),
		SourceCommit: commit, SourceCommitTime: commitTime.UTC(), BaseBranch: branch,
		KeyFiles: keys, ImageConfigHash: configHash, FugaroVersion: Version, TemplateSalt: gcp.TemplateSalt(Version),
		// The edition of the binary rendering this record, which is the
		// base image's own: the job the image is built for runs THAT fugaro,
		// so this is the field the launch-side edition warnings judge
		// (imagecheck.Record.Edition, design ee-boundary-moves §7).
		Edition: Edition(),
		// This binary's runner reads the sealed budget token; render runs
		// the base image's own fugaro, so this is the base's statement
		// (imagecheck.Record.SealedBudgetToken, what the seal gate trusts).
		// A shared image is built by this same build, whose render step is the
		// same base image's binary (design §2.6, §11), so the field is that
		// binary's statement there too and not the shared repository's.
		SealedBudgetToken: true,
		// The key is the operator's machine's, computed before the build was
		// submitted and handed to it as an input, and the record writes it as
		// it was given it (D622): the build never computes one of its own, so
		// a build that cloned something else still keys its image to the set
		// the refresh decided on. A build handed no key writes no key, and a
		// refresh cannot place a repository on a shared image by a key it does
		// not have.
		Key: key,
	}
	specJSON, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	recJSON, err := json.MarshalIndent(rec, "", "  ")
	if err != nil {
		return err
	}
	for file, data := range map[string][]byte{
		"selftest.json": specJSON, "record.json": recJSON,
		"source-commit": []byte(commit + "\n"), "built-at": []byte(rec.BuiltAt.Format(time.RFC3339) + "\n"),
	} {
		if err := os.WriteFile(filepath.Join(dir, file), data, 0o644); err != nil {
			return err
		}
	}
	return nil
}

// loadCheckout finds the git checkout containing the working directory,
// loads its fugaro.yaml, validates and checks it the way `fugaro validate`
// does, and selects the workflow. Lenient (decision L16): image build
// --local and image render, the two callers that worked offline before
// 0.6.0. Neither resolves a cloud project config of its own (no cloud
// flags), so loadCheckoutWorkflow falls back to selectedProjectConfig.
func loadCheckout(ctx context.Context, workflow string) (root string, cfg *config.Config, name string, err error) {
	root, rf, name, err := loadCheckoutWorkflow(ctx, workflow, nil, layerOptions{Lenient: true})
	if rf.Cfg == nil {
		return root, nil, name, err
	}
	return root, rf.Cfg, name, err
}

// loadCheckoutWorkflow returns the resolution beside the checkout, not just
// the config: the caller that computes the repository's spec needs the file's
// own answer for git.base_branch (infra.Inputs.FileSetsBaseBranch), which a
// resolved config no longer carries.
//
// It is loadCheckout resolved over o, against lc (nil:
// loadCheckoutResolved falls back to selectedProjectConfig, the flag-blind
// selection loadCheckout's two lenient callers have no better option for).
// runImageBuildCloud is the one strict caller, and the one that already has
// a project config of its own: design §8 lists Cloud Build submission as
// strict ("fail when the bucket cannot be read"), alongside launches and
// config show|layer|publish. It must pass the same lc openCloud resolved
// from --project/--config/--gcp-project, not nil: findLayer's bucket
// comes from that lc's own bucket_url and runs_bucket (layer_resolve.go),
// so re-deriving a flag-blind selection here could check a different
// installation's bucket override, miss the layer silently, and let the
// strict submission proceed as if none applied instead of refusing.
// Cloud Build's own layer-sha wiring (the builds/<slug>/project-layer.yaml
// copy and _PROJECT_LAYER_SHA256, §8's Cloud Build row) is image_layer.go's
// prepareLayerCopy, called from runImageBuildCloud once cfg is resolved
// here: resolving strictly here against the right lc is what lets that
// call trust cfg.Layer, rather than building on a stale or unknown one.
func loadCheckoutWorkflow(ctx context.Context, workflow string, lc *localcfg.Config, o layerOptions) (root string, rf resolvedFile, name string, err error) {
	root, rf, err = loadCheckoutResolved(ctx, "", lc, o)
	if err != nil {
		return "", rf, "", err
	}
	if name, _, err = rf.Cfg.SelectWorkflow(workflow); err != nil {
		return "", rf, "", &ExitError{Code: ExitUserError, Err: err}
	}
	return root, rf, name, nil
}

// loadCheckoutConfig is loadCheckout without selecting a workflow.
func loadCheckoutConfig(ctx context.Context) (root string, cfg *config.Config, err error) {
	return loadCheckoutConfigAt(ctx, "")
}

// loadCheckoutConfigAt is loadCheckoutConfig for the checkout holding dir
// (empty: the current directory).
func loadCheckoutConfigAt(ctx context.Context, dir string) (root string, cfg *config.Config, err error) {
	root, rf, err := loadCheckoutResolved(ctx, dir, nil, layerOptions{Lenient: true})
	return root, rf.Cfg, err
}

// loadCheckoutResolved is loadCheckoutConfigAt resolved over the project
// layer o finds, with the layer (image build passes it to Cloud Build).
func loadCheckoutResolved(ctx context.Context, dir string, lc *localcfg.Config, o layerOptions) (root string, rf resolvedFile, err error) {
	args := []string{"rev-parse", "--show-toplevel"}
	if dir != "" {
		args = append([]string{"-C", dir}, args...)
	}
	out, err := exec.CommandContext(ctx, "git", args...).Output()
	if err != nil {
		if dir != "" {
			return "", rf, &ExitError{Code: ExitUserError, Err: fmt.Errorf("%s is not inside a git checkout; it takes the checkout's PATH, not owner/name: run it from inside the checkout (for update, --repo alone), or pass the checkout's path", dir)}
		}
		return "", rf, &ExitError{Code: ExitUserError, Err: errors.New("not inside a git checkout; run this from the repository")}
	}
	root = strings.TrimSpace(string(out))
	data, err := requireFugaroYAML(filepath.Join(root, "fugaro.yaml"))
	if err != nil {
		// %w, not %v: the missing-file refusal is a value a caller can carry
		// past itself (errMissingFugaroYAML, image_build_catalog.go).
		return "", rf, userErr("%w", err)
	}
	if updateLeavesTheRemoval(ctx) {
		// The update's own read: the file as this run's removal offer leaves it
		// (F22). Every other reader resolves the bytes as they are and refuses
		// a file that still says the word (D3022).
		data, _ = fugaroYAMLWithoutRemovedMode(data)
	}
	if lc == nil {
		lc = selectedProjectConfig(ctx)
	}
	if rf, err = resolveFugaroYAML(ctx, data, lc, o); err != nil {
		return "", rf, err
	}
	problems := rf.Problems
	if rf.Cfg != nil {
		// Every offline check this file has on this installation's backend, in
		// one call: the two halves are not independent (see
		// computeCheckoutProblems), and this read is the one that used to take
		// only the compute half.
		problems = computeCheckoutProblems(rf.Cfg, root, lc)
	}
	if len(problems) > 0 {
		msgs := make([]string, len(problems))
		for i, p := range problems {
			msgs[i] = p.String()
		}
		return "", rf, &ExitError{Code: ExitUserError, Err: fmt.Errorf("fugaro.yaml has %d problem(s), see fugaro validate:\n  %s", len(problems), strings.Join(msgs, "\n  "))}
	}
	return root, rf, nil
}
