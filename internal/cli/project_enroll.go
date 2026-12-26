package cli

// `fugaro project repos` and `fugaro project sync`: enrollment as data (plan
// task 4.1, docs/project-centric/spec.md §4.3). A repository is tied to a
// project by three things, all data — its `project:` line, the project's
// allow-list, and the App's installation — and this file is the allow-list's
// own commands: `ls` prints it against what the installation has seen run,
// `add`/`rm` write one entry each, and `sync` offers what the App is installed
// on and the list does not name.
//
// Nothing here ever enrolls a repository on its own: `add` and `sync` are
// operator acts, confirmed, and a name a run wrote (the bucket's runs/<slug>/
// prefixes, Firestore's spendDaily) is printed as *seen*, never taken as an
// enrollment (B3: a slug is not invertible, and under phase 3's broadened
// runs/ grant a run of a profile can write those prefixes).
//
// The interim path 1.6 opened (P4, 12a item 3) is closed here: a new repository
// needs `repos add` or `sync`, no Terraform and no update.

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/firestore"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/bitbucket"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
)

// newProjectReposCmd is `fugaro project repos`: the project's repositories as
// data — which are enrolled, and what each one is still missing before a run of
// it can start. `ls` prints the enrolment, `status` is the doctor for one
// repository's, and `add`/`rm` edit one entry each (task 1.6's write path,
// unchanged). `project sync` — what the App is installed on — is its sibling.
//
// The group's own sentence names the whole of that and no longer the allow-list
// alone: `add`/`rm` still edit the published list, while `ls` and `status` read
// all three halves of the enrolment — this machine's config, the list and the
// App — and an operator who read "the allow-list" would not look here for the
// empty credential container that is why `status` exists (F11).
func newProjectReposCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "repos",
		Short: "The project's repositories: what is enrolled, and what each one is missing",
		Long: "The project's repositories as data. `ls` lists what is enrolled and what has run\n" +
			"here, `status` is a doctor for one repository's enrolment (or for every repository\n" +
			"when it names none), and `add` and `rm` edit the published allow-list — the one\n" +
			"entry each that admits a repository or stops admitting it. A repository is enrolled\n" +
			"by its own project line and the App's installation as much as by that list, which is\n" +
			"why `status` reads all three and names the one command each of its failing rows\n" +
			"needs.\n" +
			"\n" +
			"Nothing here admits a repository on its own: a name a run wrote is printed as seen\n" +
			"and never taken as an enrolment.",
		Args: cobra.NoArgs,
	}
	cmd.AddCommand(newProjectReposLsCmd(), newProjectReposStatusCmd(), newProjectReposAddCmd(), newProjectReposRmCmd(), newProjectReposSetCmd())
	return cmd
}

type projectReposOptions struct {
	cloud cloudOptions
	// allowListOnly is `add`'s way back to what it did before the whole
	// enrolment converged: one entry in the published allow-list and nothing
	// else. It is a flag and not the absence of a flag because the converge is
	// the ordinary act of enrolling while a pattern — owner/* — has no
	// checkout, no fugaro.yaml and no image to converge, and * is the list's
	// own entry for every repository rather than a repository at all.
	allowListOnly bool
	// noApply is --no-apply (D1565), and it is `add`'s own: the enrolment is
	// written — the repos: entry, the image mapping and the published allow-list
	// entry — and the two stages that make it live are saved for `fugaro apply`
	// instead of run here. `--allow-list-only` and `rm` have none: the
	// ETag-guarded write of the published node IS their change, and there is
	// nothing behind it to defer.
	noApply *bool
}

func newProjectReposLsCmd() *cobra.Command {
	var o projectReposOptions
	var asJSON bool
	// The Short names the list this command prints, never "running now": that
	// is `project show`'s list — the run registry's runs in flight — while
	// what is printed here is the durable seen, the runs bucket's
	// runs/<slug>/ prefixes and spendDaily, which outlive every run.
	// docs/repo-settings.md §7 words the contrast ("the durable answer is one
	// command away rather than in that output") and the sibling add/rm
	// commands point at it.
	cmd := &cobra.Command{
		Use:   "ls [--json]",
		Short: "List the allow-list and the repositories that have run here",
		Long: "One row per repository — the ones this machine's config holds and the\n" +
			"concrete names the published allow-list admits — with the image its job runs,\n" +
			"its workflows, its Claude accounts, whether the allow-list admits it and\n" +
			"whether this machine's config holds it; then the published allow_repos with\n" +
			"the source of each entry; then the repositories that have run here, which is\n" +
			"a reading of what has run and never of what is enrolled.\n\n" +
			"Nothing is written, and `add`/`rm` are the only commands that enroll.\n" +
			"--json prints the same answer as one versioned document.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return runProjectReposLs(cmd, &o, asJSON) },
	}
	cmd.Flags().BoolVar(&asJSON, "json", false, "print machine-readable output")
	addCloudFlags(cmd, &o.cloud)
	return cmd
}

func newProjectReposAddCmd() *cobra.Command {
	var o projectReposOptions
	cmd := &cobra.Command{
		Use:   "add <provider/owner/name | owner/name | pattern>...",
		Short: "Enroll a repository: one plan for the whole enrolment",
		Long: "Enrol a repository in the project, in one step. The command\n" +
			"reads what it can and never guesses one: the provider from this machine's\n" +
			"config, then the checkout's own fugaro.yaml, then its origin remote; the\n" +
			"workflows and the base branch from that fugaro.yaml; the image its job runs\n" +
			"from the workflow's catalog reference, then this project's effective image\n" +
			"map, then the catalog's default; the GitHub App ID and the Claude accounts\n" +
			"from the project's other repositories. It prints the whole list of what it\n" +
			"will change, and then does each step as far as it can, asking nothing:\n" +
			"\n" +
			"  1. the repository's own fugaro.yaml: read for its workflows and its\n" +
			"     base branch, and written only for the anchor line, through the gate,\n" +
			"     in that repository's own checkout (a repository with none gets a pull\n" +
			"     request for the starter on a branch of its own; merge it, run again:\n" +
			"     until it is merged a second run finds that pull request, writes nothing)\n" +
			"  2. this machine's project config: the repository's repos: entry\n" +
			"  3. this machine's project config: its workflow_images keys, only where a workflow differs from the default\n" +
			"  4. the published policy's allow_repos\n" +
			"  5. the publish of the policy node (fugaro update's policy stage)\n" +
			"  6. the repository's job set and its roles/run.invoker grant\n" +
			"\n" +
			"Every step is idempotent and the command is resumable: over a repository\n" +
			"already enrolled nothing is written and each step says so, and over an\n" +
			"enrolment a failure or a Ctrl-C left half done the missing steps are done\n" +
			"and the ones already done are left alone. A value it cannot read it refuses\n" +
			"with the one command that supplies it, and never guesses one.\n" +
			"\n" +
			"A repository on the project's shared jobs needs no checkout: its fugaro.yaml\n" +
			"is read from its remote, and a missing gcp_project line is printed to\n" +
			"commit. One that keeps a root of its own is deployed from its checkout, so\n" +
			"run this from it: without one the command refuses and names\n" +
			"--allow-list-only. The catalog's entry for the repository\n" +
			"is mapped and never built — the first image build is billable and it is\n" +
			"`fugaro image build <entry>`'s — and the map step starts from the map the\n" +
			"published node holds, so enrolling one repository cannot take another's\n" +
			"mapping away. Without a checkout, a repository the allow-list does not\n" +
			"admit is added to it before its fugaro.yaml is read, and stays there if\n" +
			"that read fails. The next\n" +
			"`fugaro update` deletes none of the jobs it deployed. Nothing here asks a\n" +
			"run to finish, and nothing rewrites what a run in flight holds.\n" +
			"\n" +
			"On Bitbucket the starter's pull request is opened with the installation's own\n" +
			"bitbucket-token secret — the repository's own container, or the project-wide\n" +
			"copy an owner stored and allow-listed — read with your credentials and never\n" +
			"printed or logged; a machine that holds neither is refused with the command\n" +
			"that stores one.\n" +
			"\n" +
			"--allow-list-only writes the published allow-list entry and nothing else,\n" +
			"as this command did before the enrolment converged: it is what * needs, and\n" +
			"it is how a pattern such as owner/* is admitted, or\n" +
			"bitbucket/<ws>/<KEY>/* for one Bitbucket project (without the flag a batch\n" +
			"enrols the project's admitted repositories). doctor names a project entry\n" +
			"not pinned to its UUID, or whose key now names another project.\n" +
			"\n" +
			"--no-apply writes the enrolment and stops there: the publish of the node\n" +
			"and the deploy of the repository's own root are saved in this machine's\n" +
			"record, and `fugaro apply` runs them later.\n" +
			"\n" +
			"Several names, or a pattern such as bitbucket/<ws>/* or github/<owner>/*,\n" +
			"enrol in one batch: a pattern is listed through the credentials service,\n" +
			"exclude_repos (bitbucket/<ws>/<KEY>/* excludes a project, key in lower case) drops\n" +
			"what it lists before anything is read, and each\n" +
			"repository is read from its remote. One plan, one write and one\n" +
			"publish cover the batch, and the allow-list is never widened: a\n" +
			"repository it does not admit is skipped. Each one read gets a line:\n" +
			"enrolled, already enrolled, skipped with its fix, or unread. A batch is\n" +
			"refused in a coding agent's session.",
		Args: cobra.MinimumNArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			if o.allowListOnly {
				if len(args) != 1 {
					return userErr("--allow-list-only takes exactly one repository or pattern")
				}
				return runProjectReposEdit(cmd, &o, args[0], false)
			}
			if isBulkEnrol(args) {
				return runProjectReposEnrollBulk(cmd, &o, args)
			}
			return runProjectReposEnroll(cmd, &o, args[0])
		},
	}
	addCloudFlags(cmd, &o.cloud)
	cmd.Flags().BoolVar(&o.allowListOnly, "allow-list-only", false, "Write only the allow-list entry, as this command did before the whole enrolment converged (required for *)")
	o.noApply = addNoApplyFlag(cmd)
	return cmd
}

// newProjectReposRmCmd is `fugaro project repos rm`: the inverse of `add`'s
// converge, store by store (RE4, docs/repos-management).
func newProjectReposRmCmd() *cobra.Command {
	var o projectReposOptions
	cmd := &cobra.Command{
		Use:   "rm <provider/owner/name | owner/name | pattern>",
		Short: "Un-enroll a repository: remove its enrolment and its jobs",
		Long: "Remove a repository's enrolment in one step, the way `fugaro project repos add`\n" +
			"writes it: the published allow-list entry, this machine's repos: entry, this\n" +
			"machine's image mapping, the repository's Cloud Run jobs (its workflow job\n" +
			"and its check job) and its Cloud Scheduler job. Every step is the writer the\n" +
			"enrolment used, it asks nothing, and a store that holds\n" +
			"nothing says so rather than failing. The allow-list entry is written last,\n" +
			"because it is the store this command reads to know the repository is enrolled\n" +
			"at all — so a removal left half done by an earlier failure is finished by\n" +
			"running it again.\n" +
			"\n" +
			"It keeps the repository's Terraform state and the repository root's own IAM\n" +
			"members — the grants of the repository's job accounts and of its build\n" +
			"account, on the project, on the runs bucket, on its secrets and on its image\n" +
			"registry. Neither is this command's to take away: the state is what an apply\n" +
			"of that root plans from, and the grants are members only such an apply\n" +
			"deletes. There is no command that does it: the root goes by hand,\n" +
			"docs/how-to/offboarding.md lays the sequence out, and the state goes in its\n" +
			"last step, `fugaro update --forget`. It says so before and after the write.\n" +
			"\n" +
			"Removing an allowed repository stops its runs — a run of a repository the list\n" +
			"does not admit is refused before it mints a git token — unless another entry on\n" +
			"the list still admits it, which is the case a pattern makes (github/acme/app\n" +
			"stays admitted while github/acme/* is there); it says which of the two it\n" +
			"is. It also names, before and after the write, what\n" +
			"it deliberately leaves: the provider's App installation, the built images, the\n" +
			"secrets and their versions, the run history, every pull request a run opened and\n" +
			"the remote branch. Nothing here deletes a secret, an image or a run's history.\n" +
			"\n" +
			"It is refused, with nothing written, while a live run reads a repository the\n" +
			"removal would stop admitting: it names the runs; run it again once they end.\n" +
			"\n" +
			"`*` and a pattern such as github/acme/* are allow-list entries and not\n" +
			"repositories: neither has a provider, a repos: entry, a job or a state of its\n" +
			"own, so removing one takes that entry away and says nothing about the\n" +
			"repositories it admitted.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return runProjectReposRm(cmd, &o, args[0]) },
	}
	addCloudFlags(cmd, &o.cloud)
	return cmd
}

// seenHeader introduces the seen half of `project repos ls`. It names both
// sources because the list is their union: an operator reading an entry has to
// know which of them still holds it — the bucket keeps a repository's runs
// until its objects go, spendDaily only the days inside the window read below.
const seenHeader = "repositories seen here (the runs bucket's runs/<slug>/ prefixes and Firestore's spendDaily):"

// seenWindowDays is how far back spendDaily is read. The collection holds one
// document per (day, repository) and only a finished day's document is
// durable, so the window bounds a query rather than the history: a repository
// whose runs are older than it is still named by the runs bucket, which is
// the source that keeps them.
const seenWindowDays = 30

// seenRepo is one repository this installation has seen a run of, and where
// that was read.
type seenRepo struct {
	// Name is the canonical name ("github/acme/app") when this machine's
	// config names the repository, and the storage slug otherwise: a slug is
	// a hash of the provider and the canonical name (task.Slug) and cannot be
	// turned back into one.
	Name string
	// Provider is the git provider the name carries, and "" for a slug:
	// nothing durable records which provider a slug was hashed from.
	Provider string
	// Sources are the durable sources that recorded a run of it, in the
	// order they are printed.
	Sources []string
}

// seenRepos reads the two durable sources of "which repositories have run
// here": the runs bucket's runs/<slug>/ prefixes and Firestore's spendDaily.
//
// The notes are what one of them could not answer — a project with no spend
// history, a Firebase project whose database has no mark — and never a reason
// to print nothing: the allow-list this command exists for is printed either
// way, and a note that says which half is missing is what keeps an empty seen
// list from reading as "nothing has ever run here".
//
// It writes nothing. The seen set is derived (design §4.3: "no registration
// record" — no principal on this path may write one) and a listing that wrote
// one would be the record the design refused.
func seenRepos(ctx context.Context, lc *localcfg.Config, now time.Time) ([]seenRepo, []string, error) {
	bySlug := map[string]*seenRepo{}
	add := func(slug, source string) {
		if slug == "" {
			return
		}
		r, ok := bySlug[slug]
		if !ok {
			r = &seenRepo{Name: slug, Sources: []string{source}}
			bySlug[slug] = r
			return
		}
		if !slices.Contains(r.Sources, source) {
			r.Sources = append(r.Sources, source)
		}
	}
	// The runs bucket: the durable record of the runs themselves. It is
	// opened the way every cloud command opens it, checkCloudName included —
	// a config pointing at another project's bucket is refused rather than
	// listed, which is a refusal this command must not swallow to show an
	// allow-list.
	slugs, err := runsBucketSlugs(ctx, lc, now)
	if err != nil {
		return nil, nil, err
	}
	for _, s := range slugs {
		add(s, sourceRunsBucket)
	}
	recs, why, err := spendRepos(ctx, lc, now)
	if err != nil {
		return nil, nil, err
	}
	var notes []string
	if why != "" {
		notes = append(notes, why)
	}
	for _, r := range recs {
		// spendDaily's own repo field is a display name ("acme/app") with no
		// provider, so it is not carried into the answer: a name this command
		// printed would be read as one `repos add` takes, and a bare
		// owner/name resolves only through this machine's config — the one
		// source that answers below, already.
		add(r.Slug, sourceSpendDaily)
	}
	// A slug is resolved only through this machine's config (repoBySlug,
	// which pairs a slug with the provider only the config knows): the
	// canonical form an allow-list entry needs cannot be recovered from the
	// slug, which is why an unresolved entry is printed as the slug it is.
	known := repoBySlug(lc)
	out := make([]seenRepo, 0, len(bySlug))
	for _, s := range slices.Sorted(maps.Keys(bySlug)) {
		r := *bySlug[s]
		if c, ok := known[budget.Key(s)]; ok {
			r.Name, r.Provider = c, providerOf(c)
		}
		out = append(out, r)
	}
	slices.SortFunc(out, func(a, b seenRepo) int { return strings.Compare(a.Name, b.Name) })
	return out, notes, nil
}

// The two sources, as the listing names them.
const (
	sourceRunsBucket = "the runs bucket"
	sourceSpendDaily = "spendDaily"
)

// runsBucketSlugs is the bucket's repositories: one runs/<slug>/ prefix per
// repository that has run, which is what a run's objects are stored under.
func runsBucketSlugs(ctx context.Context, lc *localcfg.Config, now time.Time) ([]string, error) {
	if lc.BucketURL() == "" {
		return nil, userErr("project %s's config names no runs bucket (bucket_url), so the repositories that have run here cannot be listed", lc.Name)
	}
	b, err := blobx.Open(ctx, lc.BucketURL())
	if err != nil {
		return nil, remote(err)
	}
	defer b.Close()
	if err := checkCloudName(ctx, b, lc, os.Getenv, now); err != nil {
		return nil, err
	}
	slugs, err := runstore.ListSlugs(ctx, b.Bucket)
	if err != nil {
		return nil, remote(fmt.Errorf("listing the runs bucket's repositories: %w", err))
	}
	return slugs, nil
}

// spendRepos is Firestore's spendDaily over the last seenWindowDays days: one
// document per (day, repository), the durable source of what ran. why is
// non-empty when the project has no spend history to read at all — the same
// degraded answers `report` gives, so the two surfaces agree on what "no
// history" means; a read that fails is an error.
//
// The database is checked to be this project's before anything is read from
// it (the mark, exactly as reportHistory checks it): these documents name
// repositories, and a config pointing budget.firebase_project at another
// installation's Firebase project would otherwise print that installation's
// repositories as this project's.
func spendRepos(ctx context.Context, lc *localcfg.Config, now time.Time) (recs []budget.DayRecord, why string, err error) {
	if lc.Budget == nil || lc.Budget.FirebaseProject == "" {
		return nil, "project " + lc.Name + " has no Firebase budget backend, so its spend history was not read", nil
	}
	// The client `report` reads its history with: one factory, so the two
	// cannot disagree about which credentials reach which database.
	fs, err := newReportFirestore(ctx, lc)
	if err != nil {
		return nil, "", err
	}
	doc, err := fs.Get(ctx, budget.MetaCollection, budget.MarkDocument)
	switch {
	case errors.Is(err, firestore.ErrNoDatabase):
		return nil, "the project's Firebase project has no Firestore database, so its spend history was not read", nil
	case errors.Is(err, firestore.ErrNotFound):
		return nil, "the project's Firestore database has no history mark (fugaro update --firebase-project has not set it up), so its spend history was not read", nil
	case err != nil:
		return nil, "", firestoreErr(lc, err)
	}
	if p, _ := doc.Fields["project"].(string); p != lc.Name {
		return nil, "", userErr("the Firestore database of Firebase project %s belongs to project %q, not %q; fix budget.firebase_project in project %s's config", lc.Budget.FirebaseProject, safetext.Strip(p), lc.Name, lc.Name)
	}
	today := budget.Day(now)
	docs, err := fs.Query(ctx, budget.SpendCollection, "date", budget.DayDate(today-seenWindowDays+1), budget.DayDate(today))
	if err != nil {
		return nil, "", firestoreErr(lc, err)
	}
	for _, d := range docs {
		// A document whose *fields* this Fugaro cannot read is left out rather
		// than failing the listing: it is one day of one repository — the
		// bucket still names the repository, and an operator who has to repair
		// a spendDaily document does not need this command to stop listing
		// what the allow-list holds (report totals such a document as a
		// warning because its figures are its answer; here they are not).
		//
		// What the query itself refuses is not left out, and this is the
		// distinction the sentence above must not be read as covering: a
		// document whose *name* firestore.Client's decode does not accept (not
		// exactly two segments after /documents/) fails the query, and the
		// listing reports that error and exits without printing — it fails
		// closed rather than silently listing a shorter history.
		//
		// That is no promise about the slug printed below, which is read from
		// the document's *fields* (budget.FromFields), not from its name.
		// Fugaro's own writer never stores a slug with a "/" in it (the ID is
		// <date>_<slug>, and firestore's validName refuses a "/" in an ID), but
		// a document written by hand can carry any slug field, a multi-segment
		// one included. Such a name is treated like every other seen name:
		// printed bounded and inert, and offered as a command only when
		// enrollableArg says it is a repository identifier.
		if r, err := budget.FromFields(d.Fields); err == nil {
			recs = append(recs, r)
		}
	}
	return recs, "", nil
}

// providerOf is the provider a canonical name carries.
func providerOf(canonical string) string {
	p, _, _ := strings.Cut(canonical, "/")
	return p
}

// seenNote is one seen entry's parenthetical: where it was read, what the
// allow-list does with it, and — for a name that is a slug — why it cannot be
// passed to the remedy as it stands. The refusal and the slug's meaning are
// project_cmd.go's own sentences (notAdmittedSentence, slugIsAHash), so the
// seen list and `project show` cannot word the same state differently.
func seenNote(r seenRepo, p reposViewRepoPublished) string {
	parts := []string{"seen in " + strings.Join(r.Sources, " and ")}
	switch {
	case p.State != "":
		// A failed lookup decides nothing, so no remedy is offered.
		parts = append(parts, reposLsPublishedCell(p))
	case !p.Admitted:
		// The sentence carries its own slug half when the name is one.
		parts = append(parts, notAdmittedSentence(r.Name))
	case r.Provider == "":
		parts = append(parts, slugIsAHash)
	}
	return "  (" + strings.Join(parts, "; ") + ")"
}

// runProjectReposEdit adds or removes one allow_repos entry. It edits the
// node's allow_repos and nothing else: the rest of the published policy is
// written back as it was read, under the ETag the read returned, so a
// concurrent publisher is refused rather than overwritten.
//
// It is a writer, so it takes every refusal `policy publish` takes before it
// writes anything: the shared config and a database that is not this
// project's (openProjectBudget, whose comment above says why), and the
// deployed rules marker (requirePolicyRules) — a policy written to a
// deployment whose marker is absent or older than this Fugaro is one the runs
// it bounds cannot read, and an edit to the allow-list is a publish of the
// list. Without that last gate `repos add`/`repos rm` were the one way to
// write the shared node the runner reads on a deployment `policy publish`
// would refuse to touch.
func runProjectReposEdit(cmd *cobra.Command, o *projectReposOptions, repo string, remove bool) error {
	ctx := cmd.Context()
	// D3425 lifted the refusal this command used to carry: editing the published
	// allow-list is an edit and not an update (D3424), so a coding agent makes it
	// as it makes any other. A removal asks nothing, and is refused while a run
	// it would stop is live.
	//
	// openProjectBudget, not openBudget: this writes the published policy node,
	// so it is a writer like `policy publish` and takes the same two refusals —
	// the shared config is not an operator's own installation (and its repos:
	// map is not the one a bare owner/name resolves against), and the database
	// must be this project's. The path is the file the generation is recorded
	// in: the edit rewrites the whole node, so it moves the generation its keys
	// are read at exactly as a publish does, and the record has to follow it.
	declined := "nothing was added to the allow-list"
	if remove {
		declined = "nothing was removed from the allow-list"
	}
	lc, db, configPath, err := openProjectBudget(ctx, o.cloud, declined)
	if err != nil {
		return err
	}
	// The allow-list is what admits a repository to the project, and F19 puts
	// it among the project-level actions: an admin of every enrolled
	// repository still cannot widen what it is admitted by. Refused here,
	// before the deployed rules are read and before the node is.
	if err := accessGateProject(ctx, lc, db, declined, "editing the published allow-list"); err != nil {
		return err
	}
	// The same read `policy publish` makes first, and for the same reason: the
	// marker says the deployed rules are new enough to read what is written.
	if err := requirePolicyRules(ctx, db, lc); err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	canonical, err := canonicalRepoArg(lc, repo)
	if err != nil {
		return err
	}
	etag, exists, raw, err := readPolicyNode(ctx, db, lc)
	if err != nil {
		return err
	}
	if !exists {
		return userErr("no policy is published for project %s (%s): 'fugaro project repos add' edits the published allow-list, so publish one first ('fugaro project policy publish')", lc.Name, projectpolicy.PathShared())
	}
	if err := refuseNewerPolicy(raw); err != nil {
		return err
	}
	p, err := publishedPolicyOf(raw, true)
	if err != nil {
		return err
	}
	warnUnknownPolicyKeys(cmd.ErrOrStderr(), p)
	// before is the list as the node holds it, under its own allocation: allow
	// is edited in place (slices.DeleteFunc shifts and clears the backing
	// array; append and Sort write it), and nonNil hands back the argument
	// itself, so the two would otherwise be one list and the diff line would
	// print the post-edit list on both sides — on a command whose point is
	// showing the operator what the edit removed.
	before := append([]string{}, nonNil(p.AllowRepos)...)
	allow := nonNil(p.AllowRepos)
	have := slices.Contains(p.AllowRepos, canonical)
	if remove && !have {
		// A name that is not an entry can still be admitted by a pattern on the
		// list, and then the removal removes nothing and refuses nothing: saying
		// only "nothing to remove" would read as if the repository had stopped
		// running.
		pattern, err := admittingEntry(ctx, newBBProjects(lc), p.AllowRepos, p.BitbucketProjectPins, canonical)
		if err != nil {
			return userErr("nothing was removed: %s is not an entry, and %v", canonical, err)
		}
		if pattern != "" {
			return userErr("%s is not an entry of the allow-list of %s; the pattern %s admits it, so its runs keep running — remove that pattern to refuse them",
				canonical, projectpolicy.PathShared(), pattern)
		}
		return userErr("%s is not on the allow-list of %s: nothing to remove", canonical, projectpolicy.PathShared())
	}
	if !remove && have {
		fmt.Fprintf(out, "%s is already on the allow-list; nothing changed\n", canonical)
		return nil
	}
	if remove {
		rest := entriesExcept(allow, canonical)
		projects := newBBProjects(lc)
		if err := refuseRemovalWhileLive(ctx, db, lc, projects, p.BitbucketProjectPins, before, rest, "", ""); err != nil {
			return err
		}
		fmt.Fprintln(out, removalWarning(projects, p.BitbucketProjectPins, allow, canonical))
		allow = rest
	} else {
		allow = append(allow, canonical)
		slices.Sort(allow)
	}
	return putAllowRepos(ctx, out, configPath, lc, db, etag, raw, before, nonNil(allow))
}

// putAllowRepos is the write every editor of allow_repos ends in: the node is
// patched to hold allow, and written back under the ETag the read returned.
//
// The node is patched, not rewritten: only allow_repos changes, and a key this
// Fugaro does not know inside `routing` — a newer release's, where Decode
// cannot list it — stays exactly as it was (patchPolicyJSON). Providers entries
// are the other half of that rule, handled before this point: an unknown key
// inside one is a refusal, not something to preserve.
//
// The line is printed after the write, not before it: it is a claim about the
// node, and a PutIfMatch that comes back refused (the policy changed while this
// ran, or the credential may not write it) left the list exactly as it was — an
// operator who read "allow_repos: [a] → [a b]" on a failed write would take the
// entry for enrolled.
//
// The generation is recorded after that write, the same record `policy publish`
// keeps and for the same reason: this is a PutIfMatch of the whole node, so the
// generation its policy keys are read at moves even though the only member that
// changed is allow_repos, and a file left naming the generation from before this
// edit would refuse the operator's next config edit against the node this very
// command wrote, with a re-seed offered as the way out that would revert it.
//
// It is recorded only when this machine's file was written from the generation
// this edit wrote against. A record that already names another one is a file
// whose keys are older than the node — another machine published in between —
// and that is D854's refusal to make, so the record is left exactly as it is and
// the next `fugaro update` still refuses and offers the re-seed: a record
// written here would hide the newer node and publish the older file over it.
func putAllowRepos(ctx context.Context, out io.Writer, configPath string, lc *localcfg.Config, db *rtdb.Client, etag string, raw []byte, before, allow []string) error {
	patched, err := patchPolicyJSON(raw, "allow_repos", allow)
	if err != nil {
		return userErr("editing %s: %v; nothing was written", projectpolicy.PathShared(), err)
	}
	if err := checkPolicyBytes(patched); err != nil {
		return err
	}
	if err := db.PutIfMatch(ctx, projectpolicy.PathShared(), etag, json.RawMessage(patched)); err != nil {
		if errors.Is(err, rtdb.ErrPrecondition) {
			return userErr("the policy changed while this ran; nothing was written: run it again")
		}
		return dbErr(lc, err, true)
	}
	fmt.Fprintf(out, "allow_repos: %v → %v\n", before, allow)
	fmt.Fprintf(out, "set %s\n", projectpolicy.PathShared())
	if lc.PolicyGeneration != etag {
		return nil
	}
	// The node is patched here and not reconciled: no craft member is
	// rewritten, so no removal record has anything to clear.
	return recordPublishedGeneration(ctx, out, db, lc, configPath, patched, nil)
}

// removalWarning is what `repos rm` prints before it removes. Removing an
// entry refuses the repository's runs — a run of a repository the list does not
// admit is stopped before it mints a git token — but only if nothing else on
// the list still admits it: `github/acme/*` admits `github/acme/app` whatever
// happens to the concrete entry, and a confirmation that said "its runs are
// refused from now on" would be telling the operator a removal stops runs it
// does not stop. Admission is the list's own matcher (projectpolicy.AdmitRepo,
// which the runner and the launcher use), so the sentence is what the next run
// will actually do.
func removalWarning(projects projectpolicy.ProjectResolver, pins map[string]string, allow []string, canonical string) string {
	if canonical == wildcardEntry {
		// The wildcard admits every repository, so what the removal refuses is
		// a set — "every repository the rest of the list does not admit", the
		// rule the command's own help states — and not one repository's runs.
		// admittedBy cannot answer this one either: it asks whether a *string*
		// is admitted, and no pattern matches the string "*". Saying "its runs
		// are refused from now on" over a list that still holds github/acme/*
		// would promise a stop the removal does not make.
		rest := entriesExcept(allow, canonical)
		if len(rest) == 0 {
			return "this removes " + canonical + " from the allow-list: it was the only entry, so runs are refused from now on"
		}
		owns := "their own"
		if len(rest) == 1 {
			owns = "its own"
		}
		return "this removes " + canonical + " from the allow-list: a repository is refused only if no other entry admits it, and " + strings.Join(rest, ", ") + " still admits " + owns + ""
	}
	still, by, err := admittedBy(projects, pins, allow, canonical)
	if err != nil {
		return "this removes " + canonical + " from the allow-list; whether a project entry still admits it is unknown: " + oneLineCLI(err.Error())
	}
	if still {
		return "this removes " + canonical + " from the allow-list, but " + by + " still admits it: its runs are not refused"
	}
	return "this removes " + canonical + " from the allow-list: its runs are refused from now on"
}

// refuseRemovalWhileLive refuses an allow-list removal from before to after
// while a live run reads a repository the removal stops admitting: the
// credentials service re-reads the list on every call, so the run's next call
// would fail. A run's repositories are owner/name, so each is tried under every
// provider kind and every provider the list names. Runs under ownSlug count as
// the removed repository's own (ownCanonical), whatever their entry says.
func refuseRemovalWhileLive(ctx context.Context, db *rtdb.Client, lc *localcfg.Config, projects projectpolicy.ProjectResolver, pins map[string]string, before, after []string, ownSlug, ownCanonical string) error {
	agents, err := inFlightRegistry(ctx, db, lc)
	if err != nil {
		return err
	}
	providers := slices.Clone(config.Providers)
	for _, e := range before {
		if p := providerOf(e); p != "" && !strings.Contains(p, "*") && !slices.Contains(providers, p) {
			providers = append(providers, p)
		}
	}
	var lookup error
	stops := func(canonical string) bool {
		was, err := projectpolicy.AdmitRepoIn(ctx, projects, before, pins, canonical)
		if err == nil && was {
			var still bool
			still, err = projectpolicy.AdmitRepoIn(ctx, projects, after, pins, canonical)
			was = !still
		}
		if err != nil {
			lookup = err
			return false
		}
		return was
	}
	var stopped []string
	for slug, runs := range agents {
		for run, e := range runs {
			hit := slug == ownSlug && ownCanonical != "" && stops(ownCanonical)
			for _, r := range append([]string{e.Repo}, e.ContextRepos...) {
				name, err := task.CanonicalRepo(r)
				if err != nil {
					continue
				}
				for _, p := range providers {
					hit = hit || stops(p+"/"+name)
				}
			}
			if hit {
				stopped = append(stopped, run)
			}
		}
	}
	if len(stopped) == 0 {
		if lookup != nil {
			return userErr("nothing was removed: %v", lookup)
		}
		return nil
	}
	return userErr("run(s) %s are live and this removal would stop them; nothing was removed: rerun once they end (fugaro runs ls)",
		runIDList(shortRunIDs(stopped)))
}

// runIDList names at most three runs, so the refusal stays one short line.
func runIDList(ids []string) string {
	if len(ids) <= 3 {
		return strings.Join(ids, ", ")
	}
	return fmt.Sprintf("%s and %d more", strings.Join(ids[:3], ", "), len(ids)-3)
}

// shortRunIDs is each run's last four characters, longer where two would share them.
func shortRunIDs(ids []string) []string {
	slices.Sort(ids)
	ids = slices.Compact(ids)
	for n := 4; ; n++ {
		out, seen, clash := make([]string, len(ids)), map[string]bool{}, false
		for i, id := range ids {
			out[i] = id[max(0, len(id)-n):]
			clash = clash || seen[out[i]]
			seen[out[i]] = true
		}
		if !clash {
			return out
		}
	}
}

// wildcardEntry is the allow-list's own entry for every repository
// (projectpolicy.ValidPattern has a branch for it, and it is the one entry that
// is not a repository at all), so removing it is a question about the set the
// rest of the list leaves rather than about one repository.
const wildcardEntry = "*"

// entriesExcept is allow without entry: the list a removal leaves.
func entriesExcept(allow []string, entry string) []string {
	rest := make([]string, 0, len(allow))
	for _, p := range allow {
		if p != entry {
			rest = append(rest, p)
		}
	}
	return rest
}

// admittedBy is the entry of allow that still admits arg once arg's own entry
// is gone — the list the removal leaves, read with the same matcher the runner
// and the launcher use (projectpolicy.MatchRepo), so the sentence above is what
// the next run will actually do.
//
// One matcher answers both questions a removal raises. A concrete repository is
// admitted by any remaining entry that matches it: the wildcard, or a pattern
// such as github/acme/*. A *pattern* being removed is moot only if some
// remaining entry admits every repository it admitted — and MatchRepo answers
// that too, because it matches its second argument as a *repository*: an entry
// that matches the string github/acme/* is one whose own segments match
// "github", "acme" and "*", which is exactly what admitting github/acme/<any>
// takes. github/*/* matches it, github/ac*/* matches it (github/ac* is every
// owner whose name starts with "ac"), and github/*/app does not — its middle
// segment would have to match the literal string "*". The reading is sound in
// the direction that matters: a pattern that matches a string matches every
// expansion of it, since a "*" stands for any run of characters within one
// segment, so no entry can be reported as still admitting a repository the
// removal really does refuse.
//
// That soundness is a property of the matcher, not of this function, and it
// takes the "*" the second argument may carry being matched as the character
// it stands for: github/acme/*app removed while github/acme/* remains is not a
// revocation, and the matcher reads it that way only because a pattern's
// wildcard is tried before literal equality (projectpolicy.matchSeg).
//
// An entry is a pattern when it carries a wildcard, and that is not a question
// for this function: MatchRepo reads a concrete repository and a pattern alike,
// because ValidPattern accepts a concrete name too (a pattern with no "*"
// matches exactly itself) — so github/acme/app removed while github/acme/* is on
// the list reads "its runs are not refused", which is what the removal does.
func admittedBy(projects projectpolicy.ProjectResolver, pins map[string]string, allow []string, arg string) (bool, string, error) {
	rest := entriesExcept(allow, arg)
	// A project pattern names no repository: it is held by an entry that covers it.
	if _, _, _, ok := projectpolicy.ProjectPattern(arg); ok {
		for _, p := range rest {
			if accesslib.PatternInside(arg, p) {
				return true, p, nil
			}
		}
		return false, "", nil
	}
	by, err := admittingEntry(context.Background(), projects, rest, pins, arg)
	return by != "", by, err
}

// configRepo finds this machine's config entry for a bare owner/name, folding
// case the way canonicalRepoArg does. The config's repos: map is keyed by the
// operator's own spelling and the loader does not fold it, so the exact lookup
// this used to be made `repos add Acme/App` refuse where
// `repos add github/Acme/App` worked, although the doc above promises the
// fold (the review finding on this change). The exact spelling is tried first,
// so an entry the operator wrote with upper-case letters is read as written
// where the argument is written the same way.
func configRepo(lc *localcfg.Config, arg string) (localcfg.Repo, bool) {
	if r, ok := lc.Repos[arg]; ok {
		return r, true
	}
	folded := task.ASCIILower(arg)
	for name, r := range lc.Repos {
		if task.ASCIILower(name) == folded {
			return r, true
		}
	}
	return localcfg.Repo{}, false
}

// enrolProvider is the provider `repos add` enrols a named repository at
// without its checkout: the entry's, then a typed provider/ prefix, then the
// one provider the allow-list admits it at. "" with no error: none of them says.
func enrolProvider(node *projectpolicy.Policy, arg, ownerName string, entry localcfg.Repo, known bool) (string, error) {
	typed, _ := splitProviderPrefix(arg)
	if known && entry.Provider != "" {
		// The entry's provider is the one admitted, so it may not overrule the one typed.
		if typed != "" && typed != task.ASCIILower(entry.Provider) {
			return "", userErr("this machine's config has %s on %s, not %s: fix one of the two and run this again", pluginwire.Printable(ownerName), pluginwire.Printable(entry.Provider), typed)
		}
		return entry.Provider, nil
	}
	if typed != "" {
		return typed, nil
	}
	admits := allowListProviders(node, ownerName)
	if len(admits) > 1 {
		spellings := make([]string, len(admits))
		for i, p := range admits {
			spellings[i], _ = projectpolicy.Canonical(p, ownerName)
		}
		return "", userErr("the allow-list admits %s as %s: write the one you mean", pluginwire.Printable(ownerName), pluginwire.Printable(strings.Join(spellings, " and ")))
	}
	if len(admits) == 1 {
		return admits[0], nil
	}
	return "", nil
}

// canonicalEnrolArg is a bulk `repos add` argument as a canonical allow-list
// entry: a pattern as canonicalRepoArg reads it, a name as a single
// `repos add` settles it (enrolProvider).
func canonicalEnrolArg(lc *localcfg.Config, node *projectpolicy.Policy, arg string) (string, error) {
	if strings.Contains(arg, "*") {
		return canonicalRepoArg(lc, arg)
	}
	ownerName, err := reposEnrolmentName(arg)
	if err != nil {
		return "", err
	}
	entry, known := configRepo(lc, ownerName)
	provider, err := enrolProvider(node, arg, ownerName, entry, known)
	if err != nil {
		return "", err
	}
	if provider == "" {
		return "", userErr("cannot tell which git provider %s is on: write it as provider/%s", pluginwire.Printable(ownerName), ownerName)
	}
	canonical, err := projectpolicy.Canonical(provider, ownerName)
	if err != nil {
		return "", userErr("the repository %s: %v", pluginwire.Printable(ownerName), err)
	}
	return canonical, nil
}

// canonicalRepoArg is the operator's argument as a canonical allow-list
// entry. A bare owner/name takes its provider from this machine's config
// (repos: is keyed by owner/name); anything else must already be canonical,
// which is what the allow-list matches, at whatever depth the repository path
// has (a nested group is a repository path like any other). Upper-case letters
// are folded — ASCII only, and a concrete name goes through
// projectpolicy.Canonical — so the entry written is one the runner's own
// canonical form could have produced. The config lookup folds with the rest
// (configRepo): the repos: map is keyed by the operator's own spelling, which
// this does not require to be lower-case, so `acme/app` and `Acme/App` find
// each other's entry instead of the second spelling refusing on a
// case-sensitive lookup.
func canonicalRepoArg(lc *localcfg.Config, arg string) (string, error) {
	if arg == "*" {
		// The allow-list's own entry for every repository — the design's
		// explicit choice (docs/project-centric/spec.md §4.3), which
		// MatchRepo reads as admitting anything. It is not a repository, so
		// neither the config lookup below (there is no owner/name to resolve a
		// provider from) nor projectpolicy.Canonical applies to it: it is
		// taken as it is — projectpolicy.ValidPattern has a branch of its own
		// for it, so there is nothing left to check here.
		// Without this branch it fell through the split to "write it as
		// provider/owner/name", so the widest list could not be written and a
		// list holding it could not be narrowed without a full republish.
		return arg, nil
	}
	parts := strings.Split(arg, "/")
	if len(parts) == 2 {
		r, ok := configRepo(lc, arg)
		if !ok || r.Provider == "" {
			return "", userErr("%q is not a repository this machine's config lists (its provider would come from there), so name it canonically: provider/owner/name, as in \"github/acme/app\" or \"bitbucket/acme/*\"", arg)
		}
		parts = []string{r.Provider, parts[0], parts[1]}
	}
	if len(parts) < 3 {
		return "", userErr("%q is not a repository: write it as provider/owner/name (github/acme/app), or as owner/name for a repository this machine's config lists", arg)
	}
	// Everything after the provider is the repository path, whatever its depth:
	// a repository may nest (task.CanonicalRepo admits "acme/group/app", and
	// projectpolicy's own Canonical pins it as valid), so
	// bitbucket/acme/group/app is the argument that allow-lists it — the form
	// ValidPattern refuses to cap and MatchRepo matches segment against segment
	// (the review finding on this change). Reading the path as exactly two
	// segments refused it with "write it as provider/owner/name", the same way
	// the cap did, and left the wildcard form as the only way to allow-list a
	// nested repository.
	provider, repo := task.ASCIILower(parts[0]), task.ASCIILower(strings.Join(parts[1:], "/"))
	canonical := provider + "/" + repo
	if !strings.Contains(canonical, "*") {
		// A concrete repository goes through projectpolicy.Canonical, the one
		// implementation of the form the runner compares an allow-list entry
		// against. A pattern is not a repository (Canonical would refuse its
		// "*"), so it is left to ValidPattern below.
		c, err := projectpolicy.Canonical(provider, repo)
		if err != nil {
			return "", userErr("%q is not a repository: %v", arg, err)
		}
		canonical = c
	}
	if err := projectpolicy.ValidWritePattern(canonical); err != nil {
		return "", userErr("%v", err)
	}
	return canonical, nil
}

// ---------------------------------------------------------------- sync

// syncAppKeyFlag is the flag that allows `project sync` to ask the credentials
// service for the App's installed repositories. Same rule as
// --check-github-app (githubapp.go): refused under a coding agent's marker
// before anything is asked.
const syncAppKeyFlag = "--github-app-key"

// syncAppIDFlag is the flag carrying the App's ID, which is a number and not a
// secret (init's own words for it).
const syncAppIDFlag = "--github-app-id"

// syncBitbucketFlag takes the Bitbucket listing instead of GitHub's. Its value
// is the workspace, and the token it needs is read from stdin or a hidden
// prompt: the flag is named here because the refusals and the help point at it,
// and it is the one flag on this command that names a credential's *source*
// rather than carrying one.
const syncBitbucketFlag = "--bitbucket"

// syncBitbucketProjectFlag narrows that listing to one project of the
// workspace.
const syncBitbucketProjectFlag = "--bitbucket-project"

// syncCheckFlag is the report-only half of the command: it prints the
// difference and writes nothing.
const syncCheckFlag = "--check"

// The Bitbucket API root and client the listing asks are the package's own
// seams (bitbucketAPIURL, bitbucketAPIClient, in doctor_brokering.go beside the
// token check that asks the same API): one root for every Bitbucket read this
// CLI makes with a person's own credential, so a test that stands a server up
// points both at it.

// providerBitbucket is the provider kind a Bitbucket repository's canonical
// name carries, the way infra's own listing carries github's.
const providerBitbucket = "bitbucket"

// projectSyncOptions are `project sync`'s flags.
type projectSyncOptions struct {
	cloud cloudOptions
	// githubAppID is the App whose installations are listed; "" takes the one
	// this machine's config holds for its repositories.
	githubAppID string
	// githubAppKey is --github-app-key: it allows the key's Secret Manager
	// read with the operator's own credentials. Without it nothing is read.
	githubAppKey bool
	// bitbucket is --bitbucket <workspace>: the workspace whose repositories
	// are listed instead of the App's installations.
	bitbucket string
	// bitbucketProject is --bitbucket-project <key>: one project of that
	// workspace.
	bitbucketProject string
	// check is --check: print the difference and write nothing.
	check bool
}

func newProjectSyncCmd() *cobra.Command {
	var o projectSyncOptions
	cmd := &cobra.Command{
		Use:   "sync [--bitbucket <workspace>] [--bitbucket-project <key>] [--check] [--github-app-id <id>] [--github-app-key]",
		Short: "Offer the provider's repositories that the allow-list does not admit",
		Long: "Ask the provider which repositories it holds and offer the ones the published\n" +
			"allow_repos does not admit, as one list written in one batch: nothing is\n" +
			"asked, and what was written is printed after the write. The accepted list is\n" +
			"written through the same ETag-guarded write `project repos add` uses; entries\n" +
			"are only ever added, so a sync never un-enrolls a repository — including one\n" +
			"the provider does not hold at all (another provider's, or one whose access was\n" +
			"removed). A repository the list already admits, a pattern included, is not\n" +
			"offered: its runs are admitted already.\n\n" +
			"The provider is GitHub's App by default: the repositories the App is installed\n" +
			"on, listed by the credentials service, which signs as the App: this machine\n" +
			"reads no key. Listing is --github-app-key: without it, nothing is asked, and\n" +
			"the flag is refused in a coding agent's session. The App ID is a number, not\n" +
			"a secret: --github-app-id, or the one this machine's config already holds.\n\n" +
			"--bitbucket <workspace> lists that workspace's repositories instead, through\n" +
			"Bitbucket's own API, and --bitbucket-project narrows the listing to one\n" +
			"project of it. The token is a workspace or project access token, read from\n" +
			"stdin or from a hidden prompt and never from an argument — an argument is in\n" +
			"the process's command line, where every process on the machine reads it, and\n" +
			"in the shell's history — and it is held in memory only for the listing.\n\n" +
			"--check prints the difference and writes nothing, whichever provider lists:\n" +
			"the published allow-list is read and left exactly as it was.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return runProjectSync(cmd, &o) },
	}
	f := cmd.Flags()
	f.StringVar(&o.bitbucket, "bitbucket", "", "list this Bitbucket workspace's repositories instead of the GitHub App's, with a Bitbucket access token read from stdin or a hidden prompt (never from an argument)")
	f.StringVar(&o.bitbucketProject, "bitbucket-project", "", "narrow --bitbucket to one project of that workspace (its project key)")
	f.BoolVar(&o.check, "check", false, "print what would be added and write nothing")
	f.StringVar(&o.githubAppID, "github-app-id", "", "the GitHub App's ID (a number, not a secret); default: the one this machine's config holds")
	f.BoolVar(&o.githubAppKey, "github-app-key", false, "list the GitHub App's repositories through the credentials service (refused in a coding agent's session)")
	addCloudFlags(cmd, &o.cloud)
	return cmd
}

// runProjectSync lists the repositories the provider holds — GitHub's App by
// default, a Bitbucket workspace behind --bitbucket — and adds the ones the
// allow-list does not admit, in one batch; with --check it prints the same
// difference and writes nothing.
//
// It is a writer of config/policy/shared, so it takes the writer's refusals
// before it reads anything: every one runProjectReposEdit takes (the shared
// config, a database that is not this project's, the deployed rules marker).
// What it never does is remove: the list it writes is the list it read plus
// what it was told to add. It asks nothing: the policy removed the typed
// confirmation this batch used to take, and what it wrote is printed after the
// write (putAllowRepos).
func runProjectSync(cmd *cobra.Command, o *projectSyncOptions) error {
	ctx := cmd.Context()
	// D3425 lifted the refusal this command used to carry: sync writes the same
	// allow_repos `repos add` writes, and an agent may make that edit (D3424).
	// What a session still cannot do is the credential read the write is built
	// from: the GitHub App's private key is refused at its own door
	// (refuseAppKeyReadInAgent) and the Bitbucket workspace token at its own
	// (syncBitbucketSource), each guarding the secret and not the write.
	declined := "nothing was added to the allow-list"
	if o.check {
		declined = "nothing was written"
	}
	lc, db, configPath, err := openProjectBudget(ctx, o.cloud, declined)
	if err != nil {
		return err
	}
	// The write is the same allow-list write `repos add` makes and needs the
	// same project-scope admin (F19); --check writes nothing and reads the
	// list, so it is not this gate's.
	if !o.check {
		if err := accessGateProject(ctx, lc, db, declined, "adding to the published allow-list"); err != nil {
			return err
		}
	}
	if err := requirePolicyRules(ctx, db, lc); err != nil {
		return err
	}
	out := cmd.OutOrStdout()
	src, err := syncSourceRepos(ctx, cmd, o, lc)
	if err != nil {
		return err
	}
	etag, exists, raw, err := readPolicyNode(ctx, db, lc)
	if err != nil {
		return err
	}
	if !exists {
		return userErr("no policy is published for project %s (%s): 'fugaro project sync' adds to the published allow-list, so publish one first ('fugaro project policy publish')", lc.Name, projectpolicy.PathShared())
	}
	if err := refuseNewerPolicy(raw); err != nil {
		return err
	}
	p, err := publishedPolicyOf(raw, true)
	if err != nil {
		return err
	}
	// The offer is what the list does not *admit*, not what it does not spell
	// out: a repository a pattern already admits runs today, so adding its
	// concrete name would change nothing and read as an enrollment the
	// operator still had to make.
	projects := newBBProjects(lc)
	projects.Want(p.AllowRepos, src.repos...)
	missing := slices.DeleteFunc(slices.Clone(src.repos), func(name string) bool {
		by, err := admittingEntry(ctx, projects, p.AllowRepos, p.BitbucketProjectPins, name)
		return by != "" || err != nil
	})
	if err := projects.failure(); err != nil {
		fmt.Fprintf(cmd.ErrOrStderr(), "note: %v; left out\n", err)
	}
	if len(missing) == 0 && projects.failure() != nil {
		fmt.Fprintf(out, "%s %d repositories; nothing to add among those that could be checked\n", src.what, len(src.repos))
		return nil
	}
	if len(missing) == 0 {
		fmt.Fprintf(out, "%s %d repositories, and the allow-list of %s already admits every one of them; nothing to add\n", src.what, len(src.repos), projectpolicy.PathShared())
		return nil
	}
	fmt.Fprintf(out, "%s %d repositories; %s does not admit %d of them:\n", src.what, len(src.repos), projectpolicy.PathShared(), len(missing))
	for _, r := range missing {
		fmt.Fprintf(out, "  %s\n", r)
	}
	if o.check {
		// The report half of the same read: what is printed above is exactly
		// what a run without the flag would write, and nothing here reaches
		// the node — putAllowRepos below is this command's only write, and the
		// ETag read above is never spent on a --check.
		fmt.Fprintf(out, "%s reports the difference only: nothing was written; rerun without it to add them\n", syncCheckFlag)
		return nil
	}
	before := append([]string{}, nonNil(p.AllowRepos)...)
	allow := append(nonNil(p.AllowRepos), missing...)
	slices.Sort(allow)
	return putAllowRepos(ctx, out, configPath, lc, db, etag, raw, before, nonNil(allow))
}

// syncSource is what a sync offers from: the repositories a provider holds,
// as the allow-list would spell them, and the words the sentences about them
// are built from. The two listings are one answer of that shape, so the offer,
// the nothing-to-add line and the count are written once for both providers.
type syncSource struct {
	// repos are the canonical names the provider holds, sorted and
	// deduplicated.
	repos []string
	// what is the subject of those sentences, without its count: "the GitHub
	// App 12345 is installed on" or "the Bitbucket workspace acme holds".
	what string
}

// syncSourceRepos reads the listing the flags name.
func syncSourceRepos(ctx context.Context, cmd *cobra.Command, o *projectSyncOptions, lc *localcfg.Config) (syncSource, error) {
	// The flag is read as written rather than by its value alone: `--bitbucket
	// ""` is a workspace an operator's script failed to fill in, and reading it
	// as "no Bitbucket" would list GitHub's repositories and offer them instead
	// of saying the workspace is missing. The same reading refuses the two
	// providers named at once: neither flag is a default the other overrides.
	if o.bitbucket != "" || cmd.Flags().Changed("bitbucket") {
		switch {
		case o.bitbucket == "":
			return syncSource{}, userErr("%s needs a workspace: write %s <workspace>, or leave the flag out to list the GitHub App's installed repositories", syncBitbucketFlag, syncBitbucketFlag)
		case cmd.Flags().Changed("github-app-id") || cmd.Flags().Changed("github-app-key"):
			return syncSource{}, userErr("%s lists a Bitbucket workspace's repositories and the GitHub App's flags (%s, %s) list GitHub's: name one provider; nothing was listed", syncBitbucketFlag, syncAppIDFlag, syncAppKeyFlag)
		}
		return syncBitbucketSource(ctx, cmd, o)
	}
	if o.bitbucketProject != "" {
		return syncSource{}, userErr("%s narrows the Bitbucket listing to one project of a workspace, so it needs %s <workspace> to list; nothing was listed", syncBitbucketProjectFlag, syncBitbucketFlag)
	}
	appID := o.githubAppID
	if appID == "" {
		appID = anyStoredAppID(lc)
	}
	if appID == "" {
		return syncSource{}, userErr("no GitHub App ID: this machine's config holds none for its repositories; pass %s (the number on the App's settings page, not a secret)", syncAppIDFlag)
	}
	installed, err := syncAppRepos(ctx, lc, appID, o.githubAppKey)
	if err != nil {
		return syncSource{}, err
	}
	return syncSource{repos: installed, what: fmt.Sprintf("the GitHub App %s is installed on", appID)}, nil
}

// syncBitbucketSource lists a Bitbucket workspace's — or one of its projects' —
// repositories, and canonicalises them into the entries the allow-list would
// hold.
//
// The token is the credential of this path and it never comes from an
// argument: readSecret is the one value entry every other secret of this CLI
// comes through, so the value is typed at a hidden prompt or piped in, and it
// is held in memory only for the listing. Nothing printed here names it: the
// sentences name the workspace and the project.
//
// A name Bitbucket answers with that is not a repository name is refused
// rather than written: the only reader of this answer offers these names as
// allow-list entries, and an entry the publisher would refuse is a repository
// an operator would believe enrolled (infra.InstalledRepos' own rule).
func syncBitbucketSource(ctx context.Context, cmd *cobra.Command, o *projectSyncOptions) (syncSource, error) {
	// The write this command makes is an agent's (D3425), and the credential it
	// is built from is not: a workspace token is a secret value, which the same
	// decision keeps a person's — the refusal the App key's read carries, at the
	// read where the value would otherwise reach the session's process.
	if err := refuseKeyReadInAgent(os.Getenv, syncBitbucketFlag, "the Bitbucket access token"); err != nil {
		return syncSource{}, err
	}
	// GODEBUG=http2debug makes Go print every HTTP/2 request with its headers,
	// this token's Authorization header among them, and GODEBUG is read before
	// main runs, so it cannot be unset in time: the same one line the App key's
	// read prints, for the credential this path reads instead.
	fmt.Fprintf(cmd.ErrOrStderr(), "%s: reads the workspace's access token from stdin or a hidden prompt and holds it in memory only for the listing; GODEBUG=http2debug in your own environment would print the token's Authorization header, so unset it first\n", syncBitbucketFlag)
	tok, err := readSecret(ctx, cmd.InOrStdin(), cmd.ErrOrStderr(), "the Bitbucket access token", false)
	if err != nil {
		return syncSource{}, err
	}
	defer clear(tok)
	names, err := bitbucket.ListRepositories(ctx, bitbucket.ListOptions{
		Workspace: o.bitbucket, Project: o.bitbucketProject,
		Token: string(tok), BaseURL: bitbucketAPIURL, HTTP: bitbucketAPIClient,
	})
	if err != nil {
		// The provider's answer is the one text on this path this command did
		// not write, and a refusal carries it out verbatim: a proxy that echoes
		// what it was sent must not be able to print the token through here.
		msg := agent.Redact(fmt.Sprintf("listing the repositories of the Bitbucket workspace %s: %v", safetext.Field(o.bitbucket), err), []string{string(tok)})
		return syncSource{}, remote(errors.New(msg))
	}
	repos := make([]string, 0, len(names))
	for _, name := range names {
		c, err := projectpolicy.Canonical(providerBitbucket, name)
		if err != nil {
			return syncSource{}, remote(fmt.Errorf("Bitbucket returned %q, which is not a repository name: %w", safetext.Field(name), err))
		}
		repos = append(repos, c)
	}
	slices.Sort(repos)
	what := fmt.Sprintf("the Bitbucket workspace %s holds", safetext.Field(o.bitbucket))
	if o.bitbucketProject != "" {
		what = fmt.Sprintf("the Bitbucket project %s of workspace %s holds", safetext.Field(o.bitbucketProject), safetext.Field(o.bitbucket))
	}
	return syncSource{repos: slices.Compact(repos), what: what}, nil
}

// syncAppRepos lists the repositories the App is installed on, through the
// credentials service behind --github-app-key: the service signs as the App,
// and this machine reads no key. Names come back as allow-list entries, and one
// that is not a repository name is refused rather than offered.
func syncAppRepos(ctx context.Context, lc *localcfg.Config, appID string, allowed bool) ([]string, error) {
	if !allowed {
		return nil, userErr("%s lists the repositories the GitHub App is installed on through the credentials service: rerun with %s", "fugaro project sync", syncAppKeyFlag)
	}
	if err := refuseAppKeyReadInAgent(os.Getenv, syncAppKeyFlag); err != nil {
		return nil, err
	}
	pc, err := appPersonCheck(lc)
	if err != nil {
		return nil, err
	}
	names, err := pc.Repositories(ctx, appID)
	if err != nil {
		return nil, userErr("the GitHub App's repositories were not listed: %s; run `%s doctor`", personCheckLine(err), selfCommand())
	}
	out := make([]string, 0, len(names))
	for _, name := range names {
		c, err := projectpolicy.Canonical(gitprov.KindGitHub, name)
		if err != nil {
			return nil, remote(fmt.Errorf("GitHub returned %q, which is not a repository name: %w", safetext.Field(name), err))
		}
		out = append(out, c)
	}
	slices.Sort(out)
	return slices.Compact(out), nil
}
