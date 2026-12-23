package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/image"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/report"
)

func newImageCmd() *cobra.Command {
	cmd := &cobra.Command{Use: "image", Short: "Build and inspect a workflow's derived container image"}
	cmd.AddCommand(newImageBuildCmd(), newImageRenderCmd(), newImageSelftestCmd(), newImageGitCredentialCmd(),
		newImageGateCmd(), newImageRecordCmd(), newImageCheckCmd(), newImageStatusCmd(), newImageRefreshCmd(),
		newImageLsCmd(), newImageAddCmd(), newImageSetCmd(), newImageRmCmd(), newImagePromoteCmd(), newImageSurveyCmd(), newImageMapCmd(),
		newImageAllowCmd(), newImagePruneCmd())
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
			// Strict on purpose: the spec lists the checks to run, hardening
			// among them, and a check this reader does not know must be refused,
			// not skipped, or the image passes a check it never ran.
			dec := json.NewDecoder(cmd.InOrStdin())
			dec.DisallowUnknownFields()
			if err := dec.Decode(&spec); err != nil {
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
	run                       *stepRun
	repo, base, tag, platform string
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
	// head, when set, is called once the gate admitted a catalog resubmit: the
	// commit it answers is what the rebuild builds, in place of the one the
	// record names (the nightly check sets none), pinned to the generation of
	// the copy it staged. `fugaro update` stages the entry's branch head here,
	// so a copy is written only for an entry this run rebuilds and the gate
	// admitted.
	head func(ctx context.Context, e config.Entry) catalogHead
}

// catalogHead is the branch head an update staged for a rebuild: its commit and
// the generation of the copy it staged, which the build must still find.
type catalogHead struct {
	Commit     string
	Generation int64
	// err stops the rebuild before anything is submitted.
	err error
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
// narrowed by job-model IM5 to the commands a person runs: the local arm of
// fugaro image build, the local check, and the refresh command all answer the
// refusal above instead, while the repository's deployed check job answers the
// exit-0 notice (a scheduled execution must not fail). It does NOT gate the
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
		Short: "Build a catalog entry's image with Cloud Build",
		Long: "Build an image with Cloud Build.\n\n" +
			"With an image catalog published (fugaro image ls lists its entries), it\n" +
			"submits the catalog entry you name, or every entry of this checkout's\n" +
			"catalog — one whose Dockerfile is another repository's is passed over.\n" +
			"An entry whose source is a Dockerfile or an inline definition is built:\n" +
			"the definition is copied into the project's bucket, the build reads that\n" +
			"one object, mounts the workflow's secrets as file secrets, smoke-tests\n" +
			"the candidate without network and promotes it into the installation's\n" +
			"shared registry with a content tag naming the definition it built. The\n" +
			"build runs as the project's build identity: a catalog build holds no\n" +
			"repository account and no repository secret, whoever's Dockerfile the\n" +
			"entry names, and it runs from any directory. An entry whose source is a\n" +
			"prebuilt image is not built: its run is the smoke of that reference\n" +
			"against the runtime contract alone, and the record it writes is what\n" +
			"fugaro doctor reads back — --no-smoke has nothing to leave out of it.\n\n" +
			"A project that has published no image catalog has nothing to build:\n" +
			"fugaro image add writes an entry, and a workflow names it with\n" +
			"image_name:. There is no per-workflow build any more, and every\n" +
			"image is a catalog entry, built as the project's build identity\n" +
			"(D3817).\n\n" +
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
	return runImageBuildFromCatalog(cmd, name, o)
}

// refWithoutASource is what --ref answers where the build reads no catalog
// entry's source: --local builds the checkout's own image with Docker, and the
// clone that would read an entry is not made for it, so a ref given with it
// pins nothing and is refused rather than ignored.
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
	root, cfg, name, err := loadCheckout(ctx, "")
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
	var workflow, cloudOutputs, reposBucket, reposSlug, key string
	cmd := &cobra.Command{
		Use:   "render",
		Short: "Print the Dockerfile that builds the workflow's derived image",
		Long: "Print the Dockerfile that builds the workflow's derived image.\n\n" +
			"Unlike other fugaro commands, this one has no --json form: its output\n" +
			"is the Dockerfile itself, not a report about one.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			var o layerOptions
			if reposBucket != "" {
				data, err := readReposCopy(cmd.Context(), reposBucket, reposSlug)
				if err != nil {
					return err
				}
				if data == nil {
					fmt.Fprintf(cmd.ErrOrStderr(), "no repo settings copy for %s: building without it\n", reposSlug)
				} else {
					o = layerOptions{Data: data, Where: reposBucket + "/" + config.ReposCopyKey(reposSlug)}
				}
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
	cmd.Flags().StringVar(&reposBucket, "repos-bucket", "", "the runs bucket holding the repository's copy of the repo settings (used by the image build)")
	cmd.Flags().StringVar(&reposSlug, "repos-slug", "", "the repository's storage slug (used by the image build)")
	cmd.Flags().StringVar(&key, imageKeyFlag, "", "the normalised dependency-set key the operator's machine computed, which the record writes as it was given it (used by the image build)")
	for _, n := range []string{"repos-bucket", "repos-slug", imageKeyFlag} {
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
// selection loadCheckout's own lenient callers have no better option for).
// A strict caller — design §8 lists Cloud Build submission as strict ("fail
// when the bucket cannot be read"), alongside launches and config
// show|layer|publish — must pass the same lc openCloud resolved from
// --project/--config/--gcp-project, not nil: findLayer's bucket comes from
// that lc's own bucket_url and runs_bucket (layer_resolve.go), so re-deriving
// a flag-blind selection here could check a different installation's bucket
// override, miss the layer silently, and let the strict submission proceed as
// if none applied instead of refusing.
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
