package cli

import (
	"context"
	"io"
	"slices"
	"time"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/firestore"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/runview"
	"github.com/dimipaun/fugaro/internal/task"
)

// This file is the one exported surface the core offers the commands the owner
// moves out of it (design ee-boundary-moves.md §10). A moved command lives in
// another package, so it cannot reach cloudEnv, cloudOptions or the helpers
// beside them; it opens a cloud through OpenCloud and reads what it needs from
// the opaque *Cloud handle. The list is closed: a command that needs something
// outside it adds the helper HERE, where it is readable, rather than reaching
// into the core from across the boundary. Every function below is a thin
// wrapper over the core's own implementation, so the two cannot drift.

// CloudFlags are the flags every command that talks to the cloud shares,
// opaque so that a moved command cannot read the project selection or the
// header behind them.
type CloudFlags struct{ o cloudOptions }

// AddCloudFlags registers --config, --project, --gcp-project and --region on
// cmd.
func AddCloudFlags(cmd *cobra.Command, f *CloudFlags) {
	addCloudFlags(cmd, &f.o)
}

// Cloud is an opened cloud environment: the resolved project config, the runs
// bucket and the compute backend, opaque so that a moved command cannot reach
// the endpoints or the opener behind them.
type Cloud struct{ env *cloudEnv }

// OpenCloud selects the project config and connects to the backend and the
// runs bucket.
func OpenCloud(ctx context.Context, f *CloudFlags) (*Cloud, error) {
	env, err := openCloud(ctx, f.o)
	if err != nil {
		return nil, err
	}
	return &Cloud{env: env}, nil
}

// OpenFromConfig connects to the backend and the runs bucket of an already
// selected project config.
func OpenFromConfig(ctx context.Context, lc *localcfg.Config) (*Cloud, error) {
	env, err := openCloudFor(ctx, lc)
	if err != nil {
		return nil, err
	}
	return &Cloud{env: env}, nil
}

// SelectProject selects the project config (the stderr header, --gcp-project
// and --region exactly as the core's own selection) and answers a cloud handle
// over it that has opened NOTHING yet: the bucket and the backend stay
// unopened, so a command whose path reads no run record pays for neither, the
// way the core's own readers open one only where they need it. Config,
// RepoSlug, BudgetDB, DBErr, Firestore and FirestoreErr read the project
// config alone and work on the handle as it is; RunsBucket, LsSlugs, LoadRows
// and ReadRunRecords need an opened one, which is OpenFromConfig over
// Config().
func SelectProject(ctx context.Context, f *CloudFlags) (*Cloud, error) {
	_, lc, err := selectProject(ctx, f.o)
	if err != nil {
		return nil, err
	}
	return &Cloud{env: &cloudEnv{lc: lc}}, nil
}

// RefuseHTTP2Debug refuses GODEBUG=http2debug, which prints every HTTP/2
// frame — request bodies, headers and credentials included — to stderr.
// getenv is the environment reader, so a test drives the refusal without
// setting the process environment.
func RefuseHTTP2Debug(getenv func(string) string) error { return refuseHTTP2Debug(getenv) }

// LiveFacts is the runs bucket the days a project has not archived yet are
// computed from, opaque so that a moved command reads it through
// budget.LiveDays and nothing else.
type LiveFacts struct{ f *lazyFacts }

// NewLiveFacts is the facts reader of a project's runs bucket, narrowed to
// slugs (empty reads every repository in the bucket). The bucket is opened on
// the first Facts call and not before, so a project with nothing live pays for
// no bucket read; Close releases it. The core's `budget show --compute` reads
// the same reader.
func NewLiveFacts(lc *localcfg.Config, warn func(string), slugs []string) *LiveFacts {
	return &LiveFacts{f: &lazyFacts{lc: lc, warn: warn, slugs: slugs}}
}

// Facts answers the runs the bucket holds, by launch day.
func (l *LiveFacts) Facts(ctx context.Context, from, to int64) (map[int64][]budget.RunFact, map[string]string, error) {
	return l.f.Facts(ctx, from, to)
}

// Close releases the bucket the first Facts call opened, if it did.
func (l *LiveFacts) Close() { l.f.close() }

// Config is the project config this cloud was opened with.
func (c *Cloud) Config() *localcfg.Config { return c.env.lc }

// CloudOverBucket is a cloud over a runs bucket alone, with no project config
// and no backend: it is what the coordinator's sweep job needs, since that job
// runs with no config file at all — Terraform gives it FUGARO_* environment
// variables and it opens the runs bucket itself. Config answers nil on it, and
// RunsBucket, ReadRun, RepoProvider and Close are the only methods that mean
// anything: everything else on this type reads the project config the sweep
// does not have.
func CloudOverBucket(b *blobx.Bucket) *Cloud { return &Cloud{env: &cloudEnv{bucket: b}} }

// NoBudgetCheck is --no-budget-check: the launch's own switch for skipping the
// budget pre-check.
func (c *Cloud) NoBudgetCheck() bool { return c.env.noBudgetCheck }

// RepoSlug is repo's slug, as run and ls take it.
func (c *Cloud) RepoSlug(ctx context.Context, repo string) (string, error) {
	return repoSlugOf(ctx, c.env.lc, repo)
}

// ReviewLevels is the three review levels the run a launch plans will run,
// resolved the way the launch's own level gate resolves them
// (launchReviewLevelsAsk asks its question of the same call): the launch's
// rigor mode, the floor the project published for it, the task's own
// review_levels block, the recipe, and the run's own request for the strongest
// review. It is what a planner that has to know what the run runs reads — an
// A/B challenger arm whose slot is a review level varies that level's model,
// so the model it must not be is this answer's.
//
// It answers the resolution's own refusal and never a set of levels the run
// may not use. warn takes the one line the resolution can have to show (a
// mode: review recipe, which allows one review step and so drops the request
// for the strongest review), which the launch's own gate prints; a caller with
// no line of its own passes io.Discard, since the resolution and its refusal
// are the same either way.
//
// A cloud over a runs bucket alone (CloudOverBucket) has no project config: it
// reads no published policy and has no provider table, so it resolves with an
// empty floor, which is the answer the gate itself gets when nothing is
// published.
func (c *Cloud) ReviewLevels(ctx context.Context, spec *task.Spec, cfg *config.Config, rcp *recipe.Recipe, warn io.Writer) (config.Levels, error) {
	levels, _, _, err := launchReviewLevels(ctx, c.env, spec, cfg, rcp, warn, false)
	return levels, err
}

// ImplicitAdmins are the implicit project admins this machine can read: the
// terraform.budget_admins of its own config, as members. The GCP project's
// owners and editors are implicit admins too (F17.3) and are not here — they
// live in its IAM policy, which no command here reads. It is what the core's
// own gates build their access.Input with, and a moved command that builds one
// — ee/register's `fugaro licence seats ls`, which places the seat holders —
// takes the same list, so the two cannot disagree about who holds admin.
func ImplicitAdmins(lc *localcfg.Config) []string { return userImplicitAdmins(lc) }

// BudgetDB is the project's budget database, checked to be the database of the
// project the cloud was opened with: a config whose budget.rtdb_url points at
// another project's database is refused, exactly as it is on the paths that
// open one in the core.
func (c *Cloud) BudgetDB(ctx context.Context) (*rtdb.Client, error) {
	lc, db, err := budgetDBFor(ctx, c.env.lc)
	if err != nil {
		return nil, err
	}
	if err := checkDBProject(ctx, db, lc); err != nil {
		return nil, err
	}
	return db, nil
}

// DBErr classifies an error of a database call: a refusal is a user error
// (exit 1), everything else, an outage included, a remote one (exit 2).
func (c *Cloud) DBErr(err error, write bool) error { return dbErr(c.env.lc, err, write) }

// Firestore is the client of the project's spend history. A project with no
// Firebase backend is refused here rather than dereferenced: the core's own
// reader checks the same two fields before it reaches for one, and a project
// that never ran `fugaro update --firebase-project` has no history to read.
func (c *Cloud) Firestore(ctx context.Context) (*firestore.Client, error) {
	lc := c.env.lc
	if lc.Budget == nil || lc.Budget.FirebaseProject == "" {
		return nil, userErr("project %s has no Firebase budget backend (budget.firebase_project is not set in its project config), so it has no spend history: an operator runs fugaro update --firebase-project %s --name %s", lc.Name, lc.GCPProject, lc.Name)
	}
	return newReportFirestore(ctx, lc)
}

// FirestoreErr classifies a Firestore read failure: a refusal names the role.
func (c *Cloud) FirestoreErr(err error) error { return firestoreErr(c.env.lc, err) }

// UserErr is a user error: ExitCode maps it to exit 1.
func UserErr(format string, args ...any) error { return userErr(format, args...) }

// RemoteErr marks err as a remote failure: ExitCode maps it to exit 2.
func RemoteErr(err error) error { return remote(err) }

// ClipRunes is s cut to n runes.
func ClipRunes(s string, n int) string { return clipRunes(s, n) }

// PaidCommandNames are the command names whose code the owner moves out of the
// core. A reader, not a seam: the commands a build holds are its own business,
// so there is no setter and a caller cannot change the list the stubs are built
// from (design docs/ee-reorg/boundary-moves.md §9, D536).
//
// The core's skill checks read it to tell a name the released binary answers to
// — the core command today, a registration after the move, the stub in a build
// carrying none of that code — from a name no build has, and to hand a paid
// name's flags to the tagged tree, where the command that carries them is
// (ee/plugincheck). It answers a copy, so a caller that appends to it changes
// nothing.
func PaidCommandNames() []string { return slices.Clone(paidCommandNames()) }

// RunsBucket is the bucket the project's runs are stored in.
func (c *Cloud) RunsBucket() *blobx.Bucket { return c.env.bucket }

// RepoProvider is repo's git provider kind, as Cloud.RepoSlug resolves it: the
// local config's entry first, then the checkout's fugaro.yaml. The reader
// CheckoutOf answers can return nil, and a nil co is an empty answer rather
// than a panic: a caller with no checkout — a launch from outside the
// repository's own (docs/run-without-checkout) — reads what the local config
// says and nothing else.
func (c *Cloud) RepoProvider(repo string, co *config.Config) string {
	return c.env.repoProvider(repo, co)
}

// Close releases the cloud's bucket and its build-record bucket.
func (c *Cloud) Close() { c.env.Close() }

// RunObjects is what the runs bucket holds about one run, before its execution
// is joined, opaque so that a moved command reads what the coordinator's sweep
// reads and nothing else.
type RunObjects struct{ o runObjects }

// ReadRun reads what the bucket knows about one run; it makes no backend call.
func (c *Cloud) ReadRun(ctx context.Context, slug, id string) (*RunObjects, error) {
	o, err := readRun(ctx, c.env, slug, id)
	if err != nil {
		return nil, err
	}
	return &RunObjects{o: o}, nil
}

// Input is the run's own objects, as the other views of one run read them.
func (r *RunObjects) Input() runview.Input { return r.o.in }

// Warning is what the read could not make sense of, for the command's stderr.
func (r *RunObjects) Warning() string { return r.o.warning }

// CheckoutOf is a memoized lookup of the working directory's fugaro.yaml, for
// repo only: what the commands that name a repository read it through.
func CheckoutOf(ctx context.Context, repo string) func() *config.Config {
	return checkoutOf(ctx, repo)
}

// ProjectReposOf is the project layer that applies to a project config, read
// the way a launch and `fugaro config repos` read it (decision L13): the
// bucket's object on every call, with a cached copy standing in only when the
// bucket cannot be reached at all and that copy is inside the offline limit —
// so a layer published since this machine last read one decides the figures
// that depend on it, rather than the copy the last read left in the cache. The
// anchor is the config's own project and gcp_project, the anchor
// `fugaro config repos` builds when it runs outside a checkout, so a caller
// that is not in one still reads the layer of the project it selected.
//
// note is the line such a caller prints when the layer is not the bucket's own
// object: the cached copy that stood in and how old it is, or why no layer
// applies. It is "" when the layer is the bucket's own object, and layer is nil
// when the project has published none. A published object this build cannot use
// is an error, never "none": the caller asked what the project published, and
// "nothing" would be a wrong answer to give it.
func ProjectReposOf(ctx context.Context, lc *localcfg.Config) (*config.ProjectRepos, string, error) {
	return projectLayerOf(ctx, lc)
}

// ParseSince parses a --since value: a positive number of days (7d), a
// positive Go duration (36h, 90m), or 0 for no bound.
func ParseSince(s string) (time.Duration, error) { return parseSince(s) }

// LsDefaultSince is the default window of a listing, which the coordinator's
// own default --since is.
func LsDefaultSince() string { return lsDefaultSince }

// LsNow is the clock a --since window is measured back from: a fixed one is
// how the listing's own tests pin that window, and the coordinator's do too.
func LsNow() time.Time { return lsNow() }

// LsSince is a --since window as the instant a read starts at: the zero time
// for a window of none, otherwise the window measured back from LsNow, which is
// what a listing's own default window is. A moved command that lists the same
// objects over the same span reads this rather than writing the rule a second
// time, so the two cannot drift.
func LsSince(window time.Duration) time.Time {
	if window <= 0 {
		return time.Time{}
	}
	return lsNow().Add(-window)
}

// Parallel calls fn(0) … fn(n-1) on up to the listing's own bound of
// goroutines.
func Parallel(n int, fn func(i int)) { parallel(n, fn) }

// OpenProvider turns the process environment into the project's code-host
// settings, the way a launch with no --provider override does: the kind to
// open and how to open it, with warn receiving the adapters' warnings.
func OpenProvider(env []string, warn func(string)) (string, gitprov.Opener, error) {
	return providerOptions(execOptions{}, env, warn)
}

// NewBudgetClient is the client of the project's database at url, acting as
// the person (ADC with the budget scopes); noAuth (fakes only) sends no
// credentials. The URL is validated first.
func NewBudgetClient(ctx context.Context, url string, noAuth bool) (*rtdb.Client, error) {
	return newBudgetClient(ctx, url, noAuth)
}

// BudgetScopes are the OAuth scopes a database token is minted with. It
// answers a copy, so a caller cannot change what the core mints for the next
// one.
func BudgetScopes() []string { return slices.Clone(budgetScopes) }

// CheckDatabaseHost refuses a database URL that is not the named Firebase
// project's own: the sweep writes only to this Fugaro project's database.
func CheckDatabaseHost(rawURL, firebaseProject string) error {
	return checkDatabaseHost(rawURL, firebaseProject)
}

const (
	// EnvProject is the project's name, which the sweep job reads out of the
	// environment Terraform sets on it.
	EnvProject = envProject
	// EnvFirebaseFP is the Firebase project the database has to belong to.
	EnvFirebaseFP = envFirebaseFP
	// EnvRTDBURL is the database to sweep.
	EnvRTDBURL = envRTDBURL
	// EnvRunsBucket is the bucket the runs are read from.
	EnvRunsBucket = envRunsBucket
)

// ReportIntentTimeout bounds one launch's declaration, as the core's own
// declarer bounds it: the declaration is advisory, and a database that is slow
// or unreachable must cost the launch a few seconds rather than the hold it is
// working inside.
const ReportIntentTimeout = reportIntentTimeout

// LsSlugs is the repositories a run reading over this cloud covers: repo's
// slug alone, or every slug in the runs bucket when repo is empty and all is
// set, else the local config's. The moved report command reads the window's
// runs through it exactly as runs ls does.
func (c *Cloud) LsSlugs(ctx context.Context, repo string, all bool, warn io.Writer) ([]string, error) {
	return lsSlugs(ctx, c.env, &lsOptions{repo: repo, all: all}, warn)
}

// LoadRows reads every run of slugs since the given instant, joins each with
// its execution and answers the rows newest first, as runs ls's own loader
// does; since's zero means no bound, and warn takes the loader's non-fatal
// problems. The moved report command's degraded path lists the run records
// through it.
func (c *Cloud) LoadRows(ctx context.Context, slugs []string, since time.Time, warn io.Writer, now time.Time) ([]runview.Row, error) {
	return loadRows(ctx, c.env, lsFilter{slugs: slugs, since: since, warn: warn}, now)
}

// RunRecord is one run's record as a bounded read of the window found it,
// opaque so that a moved command reads the three facts its by-mode rows read
// and nothing else.
type RunRecord struct{ o runObject }

// ID is the run's ID, which says when it was minted.
func (r RunRecord) ID() string { return r.o.id }

// Record is the run's result record, nil when the bucket holds none.
func (r RunRecord) Record() *runstore.Record { return r.o.record }

// RecordCorrupt is "the bucket holds a result.json this read could not use",
// as opposed to a run that has not written one.
func (r RunRecord) RecordCorrupt() bool { return r.o.recordCorrupt }

// ReadRunRecords reads the window's runs over slugs, newest first and bounded
// to max runs across every repository, the way the report's by-mode rows read
// them. until is the window's end as an instant, and the zero time means no
// end; unlaunched counts the runs that never started, and truncated says the
// window held more runs than max.
func (c *Cloud) ReadRunRecords(ctx context.Context, slugs []string, since, until time.Time, max int) ([]RunRecord, int, bool, error) {
	objs, unlaunched, truncated, err := readRunObjects(ctx, c.env, slugs, since, until, max)
	if err != nil {
		return nil, 0, false, err
	}
	out := make([]RunRecord, len(objs))
	for i, o := range objs {
		out[i] = RunRecord{o: o}
	}
	return out, unlaunched, truncated, nil
}

// UserStatsMaxRuns is how many runs one bounded read opens; it is what the
// moved report command bounds its by-mode read to.
const UserStatsMaxRuns = userStatsMaxRuns

// BudgetNow is the clock the budget commands and their surfaces measure a
// window back from, which the moved report command's own --since/--until
// window is read against.
func BudgetNow() time.Time { return budgetNow() }

// RecordOfRun is one run as a one-run day record, so the moved report
// command's run-record totals group like the history's.
func RecordOfRun(r runview.Row) budget.DayRecord { return recordOfRun(r) }

// ComputeSources is the distinct price-table source lines the rows' compute
// estimates were priced from, sorted, for the moved report command's own
// source line.
func ComputeSources(rows []runview.Row) []string { return computeSources(rows) }

// ApplyCost writes a run's cost into a one-run day record, the way both
// readers of a run record divide it.
func ApplyCost(rec *budget.DayRecord, c runstore.Cost) { applyCost(rec, c) }
