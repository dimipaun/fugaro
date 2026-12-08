package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/runview"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
)

// reviewJobAdmitted is E7's second half — whether the installation's
// credentials service admits a review caller of a project-scoped job — and it
// is TRUE since 0.21.0, on the owner's ruling of 2026-11-07 for that release.
// It was false while the admission was C3.9 and unbuilt (§1): the service
// refused a caller whose account belongs to a shared project job whole
// (internal/credsvc's Global Constraint 6), and the review caller is exactly
// that.
//
// What made it true is two merges and one property of `fugaro update`, all of
// them on this tree: the service reads its review class out of
// FUGARO_REVIEW_JOB_ACCOUNTS beside its shared job table (CSRW1, PR #1932), the
// installation module renders that variable from the review-only variants the
// deployment creates (CSRW2, PR #1934), and `fugaro update` deploys the
// credentials service on every installation that can carry one (DON1) — so the
// class this constant is about is one the update puts in front of the launcher,
// and the owner's ruling is that the wiring, and not the live check, is what
// the flip waited on. The owner-run live checks (C3.9's eleven steps, Check
// 125's steps 6 and 7) remain the owner's and are what confirms the class on a
// live installation; no agent runs them and this constant is not a claim that
// they passed.
//
// It stays a constant because the launcher can ask the service nothing: there
// is no admin route to its configuration (D143), and the admission decision is
// not visible without a call that mints a credential. What the launcher can
// still judge is the installation the service was deployed with, and that is
// what checkReviewAdmission does — the class is compiled in here since 0.21.0,
// and a launch is refused while the installation's own release predates it.
//
// A binary older than this release keeps refusing whatever the installation in
// front of it admits, because the fact is compiled in; the refusal below says
// so. A test that has to reach that refusal sets the constant to false, the way
// compressionForTest's seam is set, so the refusal and the launch both stay
// covered.
var reviewJobAdmitted = true

// reviewOnlyRecipe is the catalog recipe a review launch runs: mode: review,
// exactly one --pr — the same recipe `fugaro run --pr N --recipe review-only`
// has always used. The command resolves it by name instead of carrying a copy,
// so the reviewer's own prompt stays one file (recipe/catalog/review-only.yaml)
// and a project or agent recipe may shadow it deliberately, exactly as it may
// for fugaro run.
const reviewOnlyRecipe = "review-only"

// retiredReviewToken is the flag CS15 removed from this command, written once:
// the SetFlagErrorFunc below refuses that spelling by name, and the test that
// pins the removal (review_token_test.go's
// TestReviewTokenFlagIsRejectedWithTheFix) reads it from here.
const retiredReviewToken = "token"

// reviewOptions are `fugaro review`'s own flags: the pull request and the
// mutant. Everything else a launch needs — the repository, the ref, the
// workflow, the title, the account — is resolved from the checkout, by
// reviewSpec, which is the same builder `fugaro run --recipe review-only` goes
// through: one task shape, and a review launched by either verb is the same
// task.
//
// The account is not a flag here (CS15): the review job reaches its model by
// the project's routing table, so there is no account for `fugaro review` to
// name, and `--token` is refused with the fix rather than aliased. The account
// the launch still resolves — agent.oauth_token at the ref, else the project's
// default_claude_account — is what picks the review-only job it runs on, and it
// is read the way every other launch reads it (claudeAccountChoice).
type reviewOptions struct {
	cloud  cloudOptions
	pr     int
	mutate []string
	// codeOnly and specFile are the two flags this command shares with
	// `fugaro run --recipe review-only` (R11, D2934): the per-launch switch to
	// review the code alone, and the FILE whose text is the task the diff is
	// judged against. Both are resolved into the launch's spec by
	// resolveLaunchSpec, the one resolver both verbs go through, and refused
	// together or on a recipe that is not mode: review.
	codeOnly bool
	specFile string
	asJSON   bool
}

func newReviewCmd() *cobra.Command {
	o := &reviewOptions{}
	cmd := &cobra.Command{
		Use:   "review --pr N",
		Short: "Review a pull request in a job of its own",
		Long: "Launch an independent review of pull request N, in a container the coding\n" +
			"run never ran in.\n\n" +
			"The review runs in a job of its own and never in the repository's coding job:\n" +
			"the review-only variant of the repository's shared project job, or, where the\n" +
			"repository's workflow resolves no shared project job, the installation's\n" +
			"implicit default review-only job. No App key, no Claude token and no signing\n" +
			"key are mounted in it, and its git credential is a read-only one it fetches\n" +
			"from the installation's credentials service. It reads a fresh clone of the\n" +
			"pull request's head, writes its verdict as an artifact (fugaro review show\n" +
			"RUN prints it) and posts no comment and no review on the pull request: what\n" +
			"reaches the pull request is the owner's and the coordinator's to decide.\n\n" +
			"The account is the repository's own: agent.oauth_token in fugaro.yaml at\n" +
			"the run's ref, else the project's default_claude_account. It picks the\n" +
			"review-only job the review runs on; which credential serves its model calls\n" +
			"is the project's routing table's answer (fugaro routing ls).\n\n" +
			"A review judges the pull request against the task the run that opened it was\n" +
			"given, found through the runs bucket alone, and says what it judged against\n" +
			"in its artifact and in the against line of fugaro review show RUN. Two flags\n" +
			"ask for something else: --code-only asks for the code alone, with no task at\n" +
			"all, and --spec FILE asks for FILE's own text as the task — the way a pull\n" +
			"request no run produced is reviewed against something, redacted like every\n" +
			"other text a launcher adds and refused over " + fmt.Sprint(task.MaxReviewSpecBytes) + " bytes with its size. The\n" +
			"two are refused together. Both are on fugaro run --recipe review-only --pr N\n" +
			"as well, with the same default.\n\n" +
			"--mutate FILE:TEST asks for one mutation check: the reviewer flips a boolean\n" +
			"literal in FILE, which must be Go source in the head under review, and TEST —\n" +
			"a Go test name — must then fail. The artifact carries what was observed; it is\n" +
			"evidence and never a verdict.\n\n" +
			"--json prints the launch's own result, the run id, its job and the account, as\n" +
			"every other command's --json does. The verdict does not exist yet: it is\n" +
			"written by the job, and `fugaro review show RUN` reads it back.\n\n" +
			"A pull request whose own coding run is still going is refused: the review\n" +
			"records the head it read, and a head that moves under it would leave the\n" +
			"verdict about a commit that is no longer there.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return runReviewLaunch(cmd, o) },
	}
	f := cmd.Flags()
	f.IntVar(&o.pr, "pr", 0, "the pull request to review (required)")
	f.StringArrayVar(&o.mutate, "mutate", nil, "ask for one mutation check, as <file:test>: the Go source in the reviewed head to flip and the Go test name that must then fail; at most one")
	f.BoolVar(&o.codeOnly, "code-only", false, "review the pull request's code alone: the reviewer is given no task and judges the diff on its own merits, which is the behaviour before reviews checked the task. Refused with --spec")
	f.StringVar(&o.specFile, "spec", "", "review against the task in this FILE instead of the task of the run that opened the pull request: the way to review a pull request no run produced. Its text is redacted like any other a launcher adds, and a file over "+fmt.Sprint(task.MaxReviewSpecBytes)+" bytes is refused with its size. Refused with --code-only")
	f.BoolVar(&o.asJSON, "json", false, "print machine-readable output")
	// --token is gone, not aliased (CS15, D3176 as amended): the review job
	// reaches its model by the project's routing table, so there is no account
	// for this command to name, and a scripted launch that still passes the
	// flag is answered with a sentence naming the fix rather than pflag's bare
	// "unknown flag: --token". Only that one spelling is answered — the
	// comparison is on pflag's whole message, so every other unknown flag keeps
	// cobra's own error — and only for this command: review show never had the
	// flag, and a typo on it is not this retirement's business.
	cmd.SetFlagErrorFunc(func(c *cobra.Command, err error) error {
		if c.Name() == cmd.Name() && err.Error() == "unknown flag: --"+retiredReviewToken {
			return userErr("--%s is gone: a review reaches its model by the project's routing table, so there is no account to name. fugaro routing ls shows the table and fugaro routing set writes an entry (fugaro review --help)", retiredReviewToken)
		}
		return err
	})
	addCloudFlags(cmd, &o.cloud)
	cmd.AddCommand(newReviewShowCmd())
	return cmd
}

func runReviewLaunch(cmd *cobra.Command, o *reviewOptions) error {
	ctx := cmd.Context()
	if o.pr <= 0 {
		return userErr("--pr: use the pull request to review, as --pr 7")
	}
	mutate, err := parseMutate(o.mutate)
	if err != nil {
		return err
	}
	// The two flags this command shares with `fugaro run --recipe review-only`,
	// refused before the cloud is opened: the recipe below is checked to be
	// mode: review on a line of its own, so only R11's first half — both flags
	// together — can meet a review here, and it costs no read to say so.
	if err := reviewSpecFlagsRefusal(o.codeOnly, o.specFile, recipe.ModeReview); err != nil {
		return err
	}
	env, err := openCloud(ctx, o.cloud)
	if err != nil {
		return err
	}
	defer env.Close()
	repo, err := originRepo(ctx)
	if err != nil {
		return err
	}
	// The name resolves the launch's own way (resolveLaunchRecipe): the
	// project store's copy of it first, then the catalog, and the checkout's
	// .fugaro/recipes/ on no path (D3237). Reading the folder first, which is
	// what this did, wrote a task naming a repository recipe: the release-A
	// runner refuses that shape at bootstrap (D3304), after the run was paid
	// for.
	provider := env.repoProvider(repo, checkoutOf(ctx, repo)())
	rr, err := resolveLaunchRecipe(ctx, env, provider, repo, reviewOnlyRecipe, time.Now())
	if err != nil {
		return err
	}
	if rr.Recipe.Mode != recipe.ModeReview {
		return userErr("the recipe %q this review resolves is not a mode: review recipe, so there is no review to launch: it reviews nothing and never pushes. A project or agent recipe of that name shadows the catalog's; rename it, or review the pull request with fugaro run --pr %d --recipe %s", oneLineCLI(rr.Name), o.pr, reviewOnlyRecipe)
	}
	o2 := &runOptions{repo: repo, pr: []int{o.pr}, asJSON: o.asJSON,
		codeOnly: o.codeOnly, specFile: o.specFile}
	slug, spec, err := reviewSpec(ctx, env, o2, rr, "", 0, cmd.ErrOrStderr())
	if err != nil {
		return err
	}
	// The mode the task carries is what makes this launch a review for every
	// reader that never sees the command: finishLaunch's job variant and image
	// gate here, and the console's history of what a run was.
	spec.Mode = recipe.ModeReview
	spec.Mutate = mutate
	if err := spec.Validate(); err != nil {
		return userErr("%v", err)
	}
	if err := checkReviewLaunch(ctx, env, repo, slug, o.pr, spec, cmd.ErrOrStderr()); err != nil {
		return err
	}
	res, err := finishLaunch(ctx, env, o2, slug, spec, false, false, cmd.ErrOrStderr(), false)
	if err != nil {
		return err
	}
	// The job comes from the launch record and not from a second resolution:
	// the record is what the platform reported for THIS execution, so a name
	// this command recomputed could not disagree with the one that ran.
	l, err := runstore.Open(env.bucket.Bucket, slug, spec.RunID).ReadLaunch(ctx)
	if err != nil {
		return remote(err)
	}
	return printReviewLaunch(cmd.OutOrStdout(), res, l.Job, reviewAccount(spec), o.asJSON)
}

// parseMutate turns --mutate's <file:test> into the task's own ask. The split
// is at the LAST colon: a Go test name holds none (task's mutateTestRE), while
// a path may — and both halves are then shape-checked by task.Validate, which
// is the rule the runner applies to a hand-written task.json too, so a launcher
// and a bucket edit are held to one list rather than two.
func parseMutate(flags []string) ([]task.Mutate, error) {
	switch {
	case len(flags) == 0:
		return nil, nil
	case len(flags) > 1:
		return nil, userErr("--mutate asks for one mutation check, and one mutant is all a review runs; %d were given", len(flags))
	}
	ask := flags[0]
	i := strings.LastIndex(ask, ":")
	if i < 0 {
		return nil, userErr("--mutate %s: give the file and the test as <file:test>, such as internal/runner/reviewmode.go:TestReviewModeNeverPushes", oneLineCLI(ask))
	}
	return []task.Mutate{{File: strings.TrimSpace(ask[:i]), Test: strings.TrimSpace(ask[i+1:])}}, nil
}

// reviewAccount is the account a review launch resolved, as a document spells
// it: the task carries the unsuffixed default as no field at all, the way every
// other launch writes it (config.DefaultClaudeAccount).
func reviewAccount(spec *task.Spec) string {
	if spec.OAuthToken == "" {
		return config.DefaultClaudeAccount
	}
	return spec.OAuthToken
}

// checkReviewLaunch is every refusal a review makes before anything of it is
// written, in the order the operator would act on them: the credentials service
// the job fetches its credentials from (E7's first half, D893 (c)), the class
// that service admits (E7's second half — the binary's here, the installation's
// in checkReviewAdmission), the named account's own state (D882), and the pull
// request's coding run (spec §5).
//
// The pull request is the command's own --pr, which is checked positive before
// anything else happens, and not spec.ReviewPRs[0]: the task's own list is the
// same number (reviewSpec writes it from that flag) and is not read for its
// length here, so no caller can index an empty slice.
func checkReviewLaunch(ctx context.Context, env *cloudEnv, repo, slug string, pr int, spec *task.Spec, warn io.Writer) error {
	if err := checkReviewService(env); err != nil {
		return err
	}
	if err := checkReviewJobAdmitted(); err != nil {
		return err
	}
	if err := checkReviewAccountState(ctx, env, spec); err != nil {
		return err
	}
	return checkReviewHeadIsStill(ctx, env, repo, slug, pr, warn)
}

// checkReviewJobAdmitted is E7's second half — the service admitting a review
// caller of a project-scoped job — and it is a constant rather than a question
// (reviewJobAdmitted). Since 0.21.0 the answer is yes, so a launch goes on to
// the account's state and the pull request's head; the sentence below is what a
// binary older than that release answers, and it names the binary as the thing
// that is out of date rather than the installation: the admission is compiled
// in, so no installation state moves it, and the remedy is one upgrade — a
// newer fugaro, then the `fugaro update` that is the whole upgrade and that
// deploys the service's review class (DON1).
func checkReviewJobAdmitted() error {
	if reviewJobAdmitted {
		return nil
	}
	return userErr("this fugaro predates the release in which the credentials service admits the review job's own caller: the review's account belongs to a project-scoped job, and whether the service admits that class is not a question this launcher can ask it (E7's second half) — it is a fact the binary carries, and this one was built while the answer was no, so it refuses the launch whatever the installation in front of it admits. Upgrade Fugaro (`brew upgrade dimipaun/tap/fugaro`), then run `fugaro update` with the newer binary: that is the whole upgrade, and the command that deploys the service's review class beside the review-only job variant. Until then, review a pull request in the run's own job with fugaro run --pr N --recipe " + reviewOnlyRecipe)
}

// reviewJobFor is the job a review launch runs on: CSR7's review-only variant
// of the shared project job env.launchProjectJobFor resolved — the second job
// per (profile, provider, account), with its own service account, which mounts
// no secret at all — and never the shared job itself, which mounts the App key
// a review must not be able to read (D883). The variant is resolved from the
// coding job's own name through runner.ProjectJobOfPolicy, the computation the
// runner matches CLOUD_RUN_JOB against, so this launcher never parses a job name
// back (R2-5) and can never disagree with the policy about which profile,
// provider and account the job belongs to.
//
// A launch that resolved no shared project job has no variant to derive from: a
// repository the published policy serves no profile for keeps the per-repository
// job it has always had — a project that published no profiles at all publishes
// no job either; a repository the profile does not admit is refused long before
// this. What such a review
// runs on instead is the installation's implicit review-only job of the
// repository's own provider (implicitReviewJobFor, plan task RJ8), and starting
// the repository's own coding job in its place is the one thing this command
// exists not to do.
func (e *cloudEnv) reviewJobFor(ctx context.Context, coding *launchProjectJob, spec *task.Spec, slug string) (*launchProjectJob, error) {
	if coding == nil {
		return e.implicitReviewJobFor(ctx, spec, slug)
	}
	// A review is a run on the ordinary profile job its workflow's launch
	// resolved, and not a job of its own (spec items 2 and 7, J5d-a): the job
	// mounts no App key and no Claude token either way, so what says review is
	// the run's own marker (reviewJob, run.go) and the identity the credentials
	// service hands it — the same identity every other run of the profile job
	// carries. There is no review twin to resolve, and no account axis on the
	// name to derive one from.
	if coding.ProfileJob {
		return coding, nil
	}
	p, found, err := e.policy.read(ctx, e.lc)
	if err != nil {
		return nil, policyReadErr(err)
	}
	if !found || p == nil {
		return nil, userErr("a review runs on the review-only variant of %s, and this project has published no policy to derive it from", pluginwire.Printable(coding.Name))
	}
	profile, provider, account, ok := runner.ProjectJobOfPolicy(p, coding.Name)
	if !ok {
		return nil, userErr("the review-only variant of %s cannot be resolved: the published policy defines no such job, so there is nothing beside it to launch", pluginwire.Printable(coding.Name))
	}
	job := projectJobReviewFor(profile, provider, account, coding.Timeout)
	return &job, nil
}

// implicitReviewJobFor is the job a review launch runs on when it resolved no
// shared coding job: the installation's implicit review-only job of the
// repository's own provider (internal/infra's ProjectReviewJobs, which deploys
// one per provider an installation can carry — plan task RJ8, finding F6).
//
// The provider is derived from the slug and the repository through
// runner.ProviderForSlug, the launcher's advisory twin of the derivation the
// runner's admission makes for a per-repository run and the list internal/cli
// holds to config.Providers (TestProviderKindsAgreeWithTheConfigsList), so the
// two cannot disagree about which provider's job this launch is for. It is
// deliberately not read from the job's name or the config's entry: the local
// config's provider key is optional, a repository whose entry names none is on
// the kind its checkout's fugaro.yaml gives it (repoSlug), and the repository's
// task is the one place that says what this run is for.
//
// The job is read out of the config's own composed review set — the function
// the deployer built the deployed jobs with — and never recomputed here, so a
// gate this launcher read differently from the deployer cannot resolve a job no
// installation has and leave Cloud Run to answer 404 for a review that was never
// placed. A set that does not hold the job is a refusal, and the sentence names
// the gates the provider's job is composed behind.
//
// The account is the one axis value the job serves, and it is the project's
// DEFAULT account rather than the unsuffixed one: the job's segment is fixed at
// deployment as the axis's empty-string account (internal/infra's
// ImplicitReviewJobName), and the axis spells that account
// config.DefaultClaudeAccount — which is the name of the unsuffixed token for a
// project that names no default, and the account the published policy's
// default_claude_account maps the default to for one that does (D873's rung 4,
// copied from the owner's local config at publish). So the review's own account
// is resolved through the policy's default before the comparison
// (implicitReviewServedAccount), and a launch whose account IS that default —
// whatever it read it from, the repository's own agent.oauth_token or
// the config's default_claude_account — is the review this job serves.
//
// What is refused here is a review naming any OTHER account: the credentials
// service pairs the caller it verifies with the account that job was deployed
// for, so a launch naming another one would be admitted to a container whose
// reviewer is served as an account the task does not say.
//
// A Bitbucket review is refused unless the published node brokers the
// repository. The implicit job mounts no credential at all, so the Bitbucket
// token it works with can only come from the credentials service, and the
// service forwards that token for a repository only where the node admits it
// with proxy: true — the same document it reads when the job asks. A repository
// the node does not admit that way would be opened with no token at all: the
// run starts, reaches its git access, and dies on a missing variable a
// container's own output is the only place to read. The refusal is the launch's
// instead, and it names the job that does hold the token (the repository's own).
//
// Two more facts decide it, and they are the run's own rather than the
// deployment's: whether the project has published a policy, by which the run
// places itself in the job it is in (internal/runner's matchJobName), and, where
// that policy derives this job's name from a profile of its own, whether that
// profile admits the repository.
func (e *cloudEnv) implicitReviewJobFor(ctx context.Context, spec *task.Spec, slug string) (*launchProjectJob, error) {
	provider, ok := runner.ProviderForSlug(slug, spec.Repo)
	if !ok {
		return nil, userErr("this review was launched for the slug %s, and that is not the slug of the repository its task names (%s) under any provider kind (%s): the slug and the task must name one repository, and the job a review runs on is the review job of the repository's own provider. Nothing was launched", slug, spec.Repo, strings.Join(runner.ProviderKinds(), ", "))
	}
	job, ok := e.implicitReviewJob(provider)
	if !ok {
		return nil, userErr("a review runs on a review-only job, and this installation deploys no implicit review-only job for the provider %s: `fugaro review` reads that job out of the installation's own configuration — the same computation the install applied — and the config composes an implicit review-only job of a provider only when the credentials service is opted in (this launch got that far, so it is), a repository of that provider is recorded in the installation's repos (%s is the axis the provider's job is composed for), no profile's review variant already holds the name (%s), and the github job is composed only from a config that records exactly one GitHub App ID — the App a shared job's repositories are built from, which onboarding the repository the App serves writes: in a checkout of it, fugaro update --github-app-id <id>, then fugaro update, the whole upgrade and the command that deploys the job. Run fugaro doctor, or read the review in the run's own job with fugaro run --pr N --recipe %s",
			provider, provider, infra.ImplicitReviewJobName(provider), reviewOnlyRecipe)
	}
	// The account the job serves is read from the policy, and the policy is read
	// before the account is judged rather than after it: the two are one
	// question (the doc comment above). It is the launch's own memoized read
	// (policyReadOnce), so the placements below ask it no second time.
	p, found, err := e.policy.read(ctx, e.lc)
	if err != nil {
		return nil, policyReadErr(err)
	}
	served := implicitReviewServedAccount(p)
	if account := reviewAccount(spec); account != served {
		return nil, userErr("this review names the Claude account %q, and it runs on the installation's implicit review-only job of the provider %s, which serves one account: the project's default one (%s). That job's account segment is fixed where it is deployed, its container mounts no credential of its own, and the installation's credentials service pairs the caller it verifies with the account the job was deployed for — so a review launched onto it could not be served as the account this launch names. A launch takes its account from the repository's own agent.oauth_token, else from the project's default_claude_account: where this project reviews on %s, name it as the default_claude_account and publish the policy (fugaro project policy publish); otherwise read the review in the run's own job, which carries the account its own workflow selects, with fugaro run --pr N --recipe %s",
			pluginwire.Printable(account), provider, pluginwire.Printable(served), pluginwire.Printable(account), reviewOnlyRecipe)
	}
	if provider == gitprov.KindBitbucket && !e.nodeBrokersBitbucket(ctx, slug, spec) {
		return nil, userErr("a review of the Bitbucket repository %s runs on the installation's implicit review-only job, and that job mounts no Bitbucket token: its git access is brokered by the installation's credentials service, which forwards the token for a repository only where the published policy admits it with proxy: true — the block derived from project_secrets.bitbucket-token, and the same document the service reads when the job asks. This project's node does not admit %s that way, so a review launched onto that job would open the repository with no token at all and stop at its first git call, in the container, where nothing is left to say why. Read the review in the run's own job, which holds the repository's own token, with fugaro run --pr N --recipe %s; or broker this repository's access, by setting proxy: true on its project_secrets.bitbucket-token entry, running fugaro project policy publish, then fugaro update in %s's checkout",
			pluginwire.Printable(spec.Repo), pluginwire.Printable(spec.Repo), reviewOnlyRecipe, pluginwire.Printable(spec.Repo))
	}
	if !found || p == nil {
		return nil, userErr("a review runs on the installation's implicit review-only job, and this project has published no policy: the run is placed in that job by the job's own name whether or not a policy is published — the job is the installation's, not the policy's — and admission is the slug binding alone, so what refuses this review is the credentials service, at the run's first credential request: every credential that job has is the service's (it mounts none of its own), and the service admits an account to a repository only through the published policy's admissions, which with none admit nothing, so the run would stop inside the container this launch had already paid for. Publish the project's policy with fugaro project policy publish (fugaro doctor first, for the rules a policy is read under and the version this Fugaro writes), and this review has the policy that places it; until then, read the review in the run's own job, with fugaro run --pr N --recipe " + reviewOnlyRecipe)
	}
	if profile, provider, _, ok := runner.ProjectJobOfPolicy(p, job.Job); ok && !runner.ProjectJobIsImplicitReviewJob(p, job.Job) {
		if err := profileAdmissionRefusal(p, profile, provider, spec.Repo); err != nil {
			return nil, err
		}
	}
	return &launchProjectJob{
		Name:    job.Job,
		Profile: job.Profile,
		Timeout: time.Duration(job.TaskTimeoutS) * time.Second,
	}, nil
}

// implicitReviewServedAccount is the one Claude account the implicit review-only
// job serves, as an account is spelled everywhere else (config.DefaultClaudeAccount
// for the unsuffixed one, a name of the local config's claude_accounts for any
// other): the project's own default_claude_account where the published policy
// names one, and the unsuffixed default otherwise. An absent policy is the
// second answer, which is the one a policy-less project publishes and the one
// the job's segment carries.
//
// It is read from the policy and not from the job's account segment, which is
// the same fact spelled the other way: the deployer fixes the segment as the
// axis's empty-string account (internal/infra's ImplicitReviewJobName, the name
// e.implicitReviewJob resolves the job by), and the axis spells that account
// config.DefaultClaudeAccount — the name the credentials service admits the
// caller under. Which account that name means for this project is the policy's
// own statement (default_claude_account, D873's rung 4, resolved through the
// owner's aliases before it was published): a project that reviews as `belong`
// has its reviews served as `belong` on this job and no other, and a project
// that names no default is served as the unsuffixed account the segment stands
// for.
func implicitReviewServedAccount(p *projectpolicy.Policy) string {
	if p != nil && p.DefaultClaudeAccount != "" {
		return p.DefaultClaudeAccount
	}
	return config.DefaultClaudeAccount
}

// implicitReviewJob is the installation's implicit review-only job of provider
// as a launch runs on it, composed from the local config by the deployer's own
// function (infra.ProjectReviewJobs), and whether the config composes one at
// all. It is the same derivation the credentials service's review class is read
// from, so the name, the account and the task timeout a review launch hands the
// execution are the installation's own facts and not a second spelling of them:
// a launcher that computed the name itself would resolve a job nobody deployed,
// which is the 404 this resolution exists to avoid.
//
// Its timeout is the job's own Cloud Run task timeout, which the composed job
// carries: the implicit job is no profile's, so there is no timeout_class to
// read it from (D2387), and the number the deployer deployed the job with is
// the one that bounds a run of it. A clock this launcher and the platform agree
// on is what makes the budget token's window the job's own.
//
// A config the derivation refuses is the same answer rather than an error, and
// the states it refuses in are states in which no such job is deployed: two
// GitHub App IDs recorded, or a github profile with none, is an update that
// never converged. This is a question about a job that may simply not be there
// (implicitReviewVariant answers it the same way), and a review launch is not
// the place to report an installation's own deploy problem.
func (e *cloudEnv) implicitReviewJob(provider string) (infra.ProjectJob, bool) {
	if e.lc == nil {
		return infra.ProjectJob{}, false
	}
	jobs, err := infra.ProjectReviewJobs(e.lc, e.lc.RunsBucketName(), e.lc.UsesVertex())
	if err != nil {
		return infra.ProjectJob{}, false
	}
	job, ok := jobs[infra.ImplicitReviewJobName(provider)]
	return job, ok
}

// checkReviewService is E7's first half, and the half an owner can supply. A
// review runs on a container that mounts no secret at all (CSR7, O1): its
// read-only installation token and its account's model calls are both fetched
// from the installation's credentials service at the moment they are needed, so
// an installation that has not opted into one has nothing for the job to fetch
// anything from. The launch refuses rather than starting it, because the job's
// own failure would be the service's answer (or a missing variable) instead of
// the sentence that says what to do.
func checkReviewService(env *cloudEnv) error {
	if env.lc != nil && env.lc.CredentialsService != nil && env.lc.CredentialsService.URL != "" {
		return nil
	}
	return userErr("a review runs on the review-only job, which mounts no credential of its own: its read-only installation token and its account's model calls both come from the installation's credentials service, and this installation has none (credentials_service is not published in this project's config). An ordinary `fugaro update` deploys the service on every installation that can carry one, which needs the installation's Firebase backend (`fugaro update --firebase-project`) and at least one repository job; then `fugaro creds set github-app-key` writes the App the review's read-only token is issued for")
}

// checkReviewAccountState is D882's refusal: a review is never launched on an
// account whose mark holds it. The mark is the shared state the credentials
// service keeps (creds/marks/<name>) and the launcher reads it as any other
// state reader does — the same database, the same client the budget pre-check
// uses — so an exhausted account stops the launch here, with the reset time the
// upstream reported, rather than starting a job whose reviewer is refused a
// minute later and whose run is then retried by hand.
func checkReviewAccountState(ctx context.Context, env *cloudEnv, spec *task.Spec) error {
	name := reviewAccount(spec)
	lc, db, err := budgetDBFor(ctx, env.lc)
	if err != nil {
		return err
	}
	if err := checkDBProject(ctx, db, lc); err != nil {
		return remote(err)
	}
	marks, err := (&creds.RTDBStore{DB: db}).Marks(ctx)
	if err != nil {
		return remote(err)
	}
	state := accountStateOf(marks[name])
	if state.State == string(creds.StateAvailable) {
		return nil
	}
	return userErr("the Claude account %s is %s, so no review is started on it: a review is never retried for the account's own state, and a job launched now would be refused by the credentials service the moment its reviewer called. Name another as this repository's agent.oauth_token (or the project's default_claude_account), or wait for this one", pluginwire.Printable(name), stateText(state))
}

// checkReviewHeadIsStill refuses a review of a pull request whose own coding run
// is still going (spec §5): the artifact records the head it read, and a head
// that moves under the review would leave a verdict about a commit that is no
// longer there. It reads the runs on the pull request exactly as a follow-up
// resolves them (resolvePR: the same window, the same bucket, no cache), and
// refuses on the same three states; a run whose objects cannot be read refuses
// too, because whether the head is moving is then unknown rather than false.
func checkReviewHeadIsStill(ctx context.Context, env *cloudEnv, repo, slug string, pr int, warn io.Writer) error {
	if warn == nil {
		warn = io.Discard
	}
	now := time.Now()
	rows, err := loadRows(ctx, env, lsFilter{slugs: []string{slug}, since: now.Add(-followUpLookback), pr: pr, warn: warn, noCache: true}, now)
	if err != nil {
		return err
	}
	for _, r := range rows {
		switch r.Status {
		case runview.StatusError:
			return userErr("run %s on PR #%d can't be read (%s), so whether the head is still moving is unknown; see fugaro diagnose %s", task.ShortRun(oneLine(r.Run)), pr, oneLine(r.Reason), task.ShortRun(oneLine(r.Run)))
		case runview.StatusLaunching, runview.StatusPending, string(runstore.StatusRunning):
			return userErr("run %s on PR #%d is still %s; a review reads a head that is not moving, so wait for it to finish (fugaro runs ls --pr %d --repo %s) or cancel it", task.ShortRun(oneLine(r.Run)), pr, r.Status, pr, repo)
		case runview.StatusUnlaunched:
			fmt.Fprintf(warn, "warning: run %s on PR #%d never launched; leaving it out\n", task.ShortRun(oneLine(r.Run)), pr)
		}
	}
	return nil
}

// reviewLaunchJSON is `fugaro review --json`'s document: the launch's own
// result, the shape every command's --json shares, beside the two facts this
// command adds about it — the job the execution landed on (the review-only
// variant, from its launch.json) and the account it runs as.
type reviewLaunchJSON struct {
	launchResult
	Job     string `json:"job"`
	Account string `json:"account"`
}

// printReviewLaunch is printLaunch for a review: the same line and the same
// --json document every other launch prints, plus the job and the account —
// which job a review landed on is the whole point of the command, and it is not
// a field the shared shape carries.
func printReviewLaunch(w io.Writer, res launchResult, job, account string, asJSON bool) error {
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(reviewLaunchJSON{launchResult: res, Job: job, Account: account})
	}
	if err := printLaunch(w, res, false); err != nil {
		return err
	}
	_, err := fmt.Fprintf(w, "  job %s\n  account %s\n", oneLine(job), pluginwire.Printable(account))
	return err
}

// reviewShowOptions are `fugaro review show`'s flags: the config selection every
// cloud command shares, and the one output shape.
type reviewShowOptions struct {
	cloud  cloudOptions
	asJSON bool
}

func newReviewShowCmd() *cobra.Command {
	o := &reviewShowOptions{}
	cmd := &cobra.Command{
		Use:   "show RUN",
		Short: "Print a review run's verdict artifact and its markdown",
		Long: "Print what a review run wrote: its verdict artifact (review.json), and the\n" +
			"same review rendered as markdown (review.md). RUN is <repo-slug>/<run-id>.\n\n" +
			"--json prints the artifact's own JSON alone, byte for byte as the review job\n" +
			"wrote it, so the bytes are the ones the service signed and a reader that\n" +
			"checks the signature (the sidecar object review.json.sig) is checking those\n" +
			"bytes.\n\n" +
			"A run that is still going has no artifact yet; the command says so rather than\n" +
			"printing an empty review.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return runReviewShow(cmd, o, args[0]) },
	}
	cmd.Flags().BoolVar(&o.asJSON, "json", false, "print the artifact's own JSON alone, exactly as the review job wrote it")
	addCloudFlags(cmd, &o.cloud)
	return cmd
}

func runReviewShow(cmd *cobra.Command, o *reviewShowOptions, run string) error {
	ctx := cmd.Context()
	slug, id, err := parseRunRef(run)
	if err != nil {
		return err
	}
	env, err := openCloud(ctx, o.cloud)
	if err != nil {
		return err
	}
	defer env.Close()
	s := runstore.Open(env.bucket.Bucket, slug, id)
	data, err := s.ReadFile(ctx, runstore.ArtifactPrefix+runner.ReviewArtifactName)
	if err != nil {
		return reviewArtifactUnreadable(run, err)
	}
	out := cmd.OutOrStdout()
	if o.asJSON {
		return writeObject(out, data)
	}
	md, err := s.ReadFile(ctx, runstore.ArtifactPrefix+runner.ReviewMarkdownName)
	if err != nil {
		return reviewArtifactUnreadable(run, err)
	}
	if line := reviewAgainstLine(data); line != "" {
		if _, err := fmt.Fprintln(out, line); err != nil {
			return err
		}
	}
	if err := writeObject(out, data); err != nil {
		return err
	}
	return writeObject(out, md)
}

// reviewAgainstLine is the one line `fugaro review show` prints saying what the
// review judged the pull request against (R8): the run whose stored task it
// was, the digest of a hand-supplied file, or none with the reason the launcher
// wrote. It is read from the artifact's own bytes — the bytes --json prints
// unpolluted — and the record is taken only when it holds up (Against.Validate),
// so an artifact whose against is not one this build knows prints no line
// rather than a line naming a source nobody defined.
//
// An artifact written before the field existed carries none, and none is what
// this prints for it: nothing is better than inventing what an older review was
// checked against. The line never reaches --json, whose bytes are the job's own
// and are printed as they stand.
func reviewAgainstLine(data []byte) string {
	var doc struct {
		Against *runstore.Against `json:"against"`
	}
	if err := json.Unmarshal(data, &doc); err != nil || doc.Against == nil {
		return ""
	}
	a := *doc.Against
	if err := a.Validate(); err != nil {
		return ""
	}
	switch a.Source {
	case runstore.AgainstSourceRun:
		return "against: run " + oneLineCLI(a.Run)
	case runstore.AgainstSourceFile:
		if a.SHA256 == "" {
			return "against: file"
		}
		return "against: file " + oneLineCLI(a.SHA256)
	default:
		return "against: none (" + oneLineCLI(a.Reason) + ")"
	}
}

// reviewArtifactUnreadable words a failed read of a review artifact. The one
// case worth telling apart from a bucket that refused the read is the run that
// has no artifact: a review still going (the job writes all three objects
// together, at the end), a run that is not a review at all, and a review whose
// sign call failed — which writes nothing (CSR3) — all land here, and the run's
// own record is what tells them apart.
func reviewArtifactUnreadable(run string, err error) error {
	if errors.Is(err, runstore.ErrNotFound) {
		return userErr("%s has no review artifact: the review job writes review.json when it finishes, so this is a run that is still going, a review whose signature could not be made (it then writes nothing), or a run that is not a review. See fugaro diagnose %s", oneLineCLI(run), oneLineCLI(run))
	}
	return remote(err)
}

// reviewFindings is the findings section a fix round's brief opens with: the
// issues of review run reviewRun (CSR5, D887), rendered by runner.FixFindings
// — bounded, quoted, nonce-delimited, and naming the review run — for the
// launcher to put in front of the follow-up's own instructions.
//
// reviewRun is the reference the launcher passed: <repo-slug>/<run-id>, or a
// bare run id, read from the repository this fix round is for. A reference
// that names another repository is refused, and so is a reference whose path
// and whose artifact disagree: the artifact is read from exactly where fugaro
// review show reads it, and its own claims are checked against this launch
// before any of its text is used, so a brief cannot quote a review of
// somewhere else nor name a run nobody read. The section that is rendered
// names the reference this launcher read, never the artifact's claim about
// itself.
//
// A verdict is a verdict only once its signature is checked (CSR10, D892(a)),
// so this reader is a VERIFYING one: the sidecar beside the artifact is
// verified by the installation's credentials service over the artifact's exact
// stored bytes before the verdict is read at all, and it FAILS CLOSED (spec
// §6): a read or a decode that fails, and every way the service's answer can
// be other than yes, refuses the launch — never "nothing to check" — because a
// brief whose findings nobody verified is worse than no run at all. Every
// refusal names the review run and quotes no field of the review's own prose
// (spec §7).
//
// The verdict is acted on only when it is the one that asks for a fix: a
// `fix first` becomes the brief, while a `ship` or a `reject` refuses and
// points at fugaro review show for the findings (Open item 2's answer,
// 2026-11-05) — a brief built from a verdict that asked for no fix is a fix
// round nobody asked for.
func reviewFindings(ctx context.Context, env *cloudEnv, repo, reviewRun string, pr int) (string, error) {
	slug, id := "", reviewRun
	if strings.Contains(reviewRun, "/") {
		var err error
		if slug, id, err = parseRunRef(reviewRun); err != nil {
			return "", err
		}
	} else if !task.ValidRunID(reviewRun) {
		return "", userErr("--review-run %q must look like 20260926-221530-a1b2, or <repo-slug>/<run-id>", oneLineCLI(reviewRun))
	}
	own, err := env.repoSlug(repo, checkoutOf(ctx, repo))
	if err != nil {
		return "", err
	}
	if slug == "" {
		slug = own
	} else if slug != own {
		return "", userErr("--review-run %s is a review of %s, and this fix round is for %s: a brief carries the findings of its own repository", oneLineCLI(reviewRun), oneLineCLI(slug), oneLineCLI(own))
	}
	ref := slug + "/" + id
	store := runstore.Open(env.bucket.Bucket, slug, id)
	data, err := store.ReadFile(ctx, runstore.ArtifactPrefix+runner.ReviewArtifactName)
	if err != nil {
		if errors.Is(err, runstore.ErrNotFound) {
			return "", reviewArtifactUnreadable(ref, err)
		}
		return "", remote(err)
	}
	art, err := runner.DecodeReviewArtifact(data)
	if err != nil {
		return "", userErr("%s has no readable review artifact: %s. A fix round carries a review's findings into its brief, so a verdict this launcher cannot read refuses the launch rather than starting a run that fixes nothing. See fugaro review show %s", oneLineCLI(ref), safetext.Field(err.Error()), oneLineCLI(ref))
	}
	switch {
	case art.ReviewRun != id:
		return "", userErr("--review-run %s holds the artifact of review run %s: a brief carries the findings of the review it names", oneLineCLI(ref), oneLineCLI(art.ReviewRun))
	case art.Repository != slug:
		return "", userErr("--review-run %s holds the artifact of a review of %s: a brief carries the findings of its own repository", oneLineCLI(ref), oneLineCLI(art.Repository))
	case art.PR != pr:
		return "", userErr("--review-run %s holds the artifact of a review of pull request #%d, and this fix round is for #%d: a brief carries the findings of the review it names", oneLineCLI(ref), art.PR, pr)
	}
	// The sidecar, read from the same prefix the artifact was read from: the
	// digest the service is asked about is the SHA-256 of the bytes above, so
	// the signature and the object are the same read.
	sig, err := store.ReadFile(ctx, runstore.ArtifactPrefix+runner.ReviewSignName)
	if err != nil {
		if errors.Is(err, runstore.ErrNotFound) {
			return "", userErr("%s has no signature beside its review artifact (%s is absent), and an unverified verdict is not one to act on: a fix round is launched only on a review the installation's credentials service signed. See fugaro review show %s", oneLineCLI(ref), runner.ReviewSignName, oneLineCLI(ref))
		}
		return "", remote(err)
	}
	// The account the verify call names has ONE source: the account of the
	// review job this launcher resolved, which the review run's own task
	// carries (the axis's empty account is spelled as no field, so the mapping
	// is the launch's own rule). The artifact has no account field by design —
	// an artifact that could name the key that verifies it would choose its own
	// verifier — and the run's record is deliberately not a source (its
	// oauth_account is informational and written by the job itself).
	reviewSpec, err := store.ReadTask(ctx)
	if err != nil {
		return "", userErr("%s's own task cannot be read (%s), and the account a verdict is verified under is the review run's own: without it there is no key to ask about, so the brief is refused rather than built on a guess. See fugaro diagnose %s", oneLineCLI(ref), safetext.FieldErr(err), oneLineCLI(ref))
	}
	// The head the call demands, from the forge rather than from the artifact:
	// a validly signed verdict for an earlier head of the same pull request is
	// a replay, and the artifact's own head_sha is the claim being checked.
	head, err := reviewHead(ctx, env, repo, pr)
	if err != nil {
		return "", err
	}
	verifier, err := reviewVerifier(ctx, env, reviewAccount(reviewSpec), id, slug)
	if err != nil {
		return "", err
	}
	want := runner.ReviewExpectation{ReviewRun: id, Repository: slug, PR: pr, HeadSHA: head}
	if _, err := runner.VerifyReviewArtifact(ctx, data, string(sig), want, verifier); err != nil {
		return "", userErr("%s: %s. A fix round carries a review's verdict into its brief only when the installation's credentials service verifies the signature over the artifact's own bytes, so this launch is refused rather than started on a verdict nobody checked. See fugaro review show %s", oneLineCLI(ref), safetext.Field(err.Error()), oneLineCLI(ref))
	}
	// The signature said the artifact is the one this launch is for; the
	// verdict says whether it asks for a fix at all. Only `fix first` does, and
	// the other two words are refused rather than carried: the findings of a
	// ship or a reject are one fugaro review show away, while a brief built
	// from them is a fix round nobody asked for.
	if art.Verdict != reviewFixFirst {
		return "", userErr("--review-run %s holds a review whose verdict is %q, and only a review that asks for a fix becomes a fix round's brief: read its findings with fugaro review show %s", oneLineCLI(ref), safetext.Field(art.Verdict), oneLineCLI(ref))
	}
	return runner.FixFindings(ref, art.Issues), nil
}

// reviewFixFirst is the one verdict word that asks for a fix round: the
// artifact's own closed set is ship, fix first and reject (runner's
// reviewVerdicts, held by DecodeReviewArtifact), and the launcher acts on the
// one of them that asks for the work this launch does.
const reviewFixFirst = "fix first"

// writeObject writes one object's bytes and a closing newline, so two objects
// printed one after the other stay two: review.json is stored without a
// trailing newline, and the end of the artifact and the start of the markdown
// would otherwise be one line.
func writeObject(w io.Writer, data []byte) error {
	if _, err := w.Write(data); err != nil {
		return err
	}
	if len(data) > 0 && data[len(data)-1] == '\n' {
		return nil
	}
	_, err := io.WriteString(w, "\n")
	return err
}
