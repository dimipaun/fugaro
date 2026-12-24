package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"gocloud.dev/blob"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/lift"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/recipe"
	"github.com/dimipaun/fugaro/internal/repofiles"
)

// update_lift.go is the lift step (L8) of the converge, in the release D3305
// ends the migration in: what is left of the step is spec §4's "refused at
// update", read under the HARD RULE on `fugaro update` as NAMED and never as a
// stop of the run (XB5).
//
// Release A migrated: `update` moved what a repository's own file declared into
// the project, wrote the recipes into the store and lowered the caps, and
// recorded each repository it had migrated. Release B refuses a lifted key, an
// empty `rigor:` block and a `.fugaro/recipes/` folder at `validate`, at
// `update` and at a default-branch launch (XB1, XB6, XB2), so this stage
// migrates nothing: it reads every repository the project can list at its
// default branch and prints, for each one, what that branch still writes that
// this release refuses — C1's own sentence per lifted key, the one `validate`
// prints and a launch refuses with (config.LiftedKeyNotes), and PR5's own diff
// for the folder, the one `doctor`, `validate` and the launch print
// (recipesCleanupDiff).
//
// # It asks nothing and stops nothing
//
// The stage is mostly a read with lines: it opens the runs bucket for the
// project's recipe store, reads the repositories through the provider's
// credential (the read every other repository read of this command makes), and
// prints. It has no confirmation, so it answers Done — with the count of the
// repositories it named — or Skipped where it could not read the world at all,
// and nothing of the run waits on it: a person fixes what it named in their own
// checkout, which is the HARD RULE's one documented upgrade step. Nothing is
// typed anywhere in this file and no step of it waits on a question
// (docs/no-prompt-policy).
//
// # The one thing it writes
//
// An applying `fugaro update` takes the retired `agent.auth` out of every
// checkout this machine holds (#5124, update_retired_auth_file.go): a plain
// edit in a git working tree, which the person reviews and commits or does not,
// and the line it prints says what the value became. Every other door, and a
// planning run, names the key as a retired one and edits nothing. The read
// decides and the execution pass writes, so the loop's read-only preview
// (initflow.loop.preview) edits no working tree and a plan read again after a
// hold still names the removal.
//
// # What it names
//
//   - Every lifted key a repository's default branch still writes, in C1's
//     sentence: the key's own path, what became of it and the command that
//     states it in its new home.
//   - Every file of a `.fugaro/recipes/` folder that branch still holds, in
//     PR5's diff: the removal (`git rm -r .fugaro/recipes`) only where every
//     file's copy is in the project store, and `fugaro recipes publish <file>`
//     first for one that is not, because the file is then the only place that
//     text exists.
//   - Every admit pattern the reader could not expand and every repository it
//     could not read (D3306), in a line of their own: what such a repository
//     still writes cannot be named here, and a default-branch launch is where
//     it is met.

// liftKeyRead is the command the credential refusal names when this stage
// cannot read a repository's key (refuseKeyReadAt): the read is the update's
// own, so the fix it names is the command the operator is already running.
const liftKeyRead = "fugaro update"

// liftRepositories is the one thing this stage reads the world through, and it
// is a seam for the reason it has always been one: a test has no account to
// read a repository with. Production reads repofiles.Read.
var liftRepositories = readLiftRepositories

// liftStage is the stage itself.
type liftStage struct {
	e       *initEngine
	planned bool
	p       *liftPlan
	err     error

	// said is the once-guard of the lines: Check runs twice in an applying run
	// (the preview's read-only pass and the execution pass), the plan behind
	// them is read once, and the lines are the one thing here that must not be
	// said twice.
	said bool

	// held is the repositories the run held before this stage (initflow.Held,
	// D3644): they are left as they are, so this run names nothing for one of
	// them and the rest are named as usual (UR5).
	held []string
}

func newLiftStage(e *initEngine) *liftStage { return &liftStage{e: e} }

// Held is the repositories the run held before this stage (initflow.Held): the
// stage names what a repository's default branch still writes, and a held
// repository is left exactly as it is, so this run names nothing for it and
// says so in its line (D3644, UR5).
//
// The repository stage holds a repository during its apply, after the preview
// has already read this stage's plan, so the set at the execution pass can be
// one the plan was not built with. A plan built before that hold names what the
// held repository writes; it is dropped and read again, and the lines are
// rebuilt with it (UR5).
func (s *liftStage) Held(held []string) {
	if s.planned && !slices.Equal(s.held, held) {
		s.planned, s.said = false, false
	}
	s.held = held
}

// forget drops the plan so the next read goes through the credentials service
// as it is now.
func (s *liftStage) forget() { s.planned, s.said = false, false }

func (liftStage) Name() string { return initflow.Lift }

func (liftStage) Left() initflow.Left {
	return initflow.Left{Stage: initflow.Lift, Kind: initflow.LeftCommand, Text: selfCommand() + " update"}
}

// liftPlan is one read of everything the naming is made of — the project's
// recipe store, the repositories this project can list at their default
// branches, and the admits that are further repositories to read — and the
// whole of what this run says about them. It is read once (plan), and the
// check and the plan work from it; the bucket handle is not kept, because a
// handle held across two phases of the loop would have to be closed by
// whichever of them ran last (the layer stage's own reason).
type liftPlan struct {
	url   string // the runs bucket, as this machine reads it
	lines []string

	// unread is whether a repository could not be read, which a moved
	// credentials service may now serve.
	unread bool

	// throttled is the retry time of each repository the rate limit left
	// unread, which the run says in one line (sayThrottle).
	throttled []time.Time

	// named is the repositories this run found still writing something this
	// release refuses, which is what the stage's own sentence counts.
	named int

	// skip is a sentence for a state in which this stage has nothing to read,
	// and it is the stage's whole answer then. skipUndone says the skip is not
	// "nothing to name" but "nothing could be read": the step this stage was
	// run for stays owed (initflow.Status.Undone).
	skip       string
	skipUndone bool

	// authRemoval is true for the update door's applying run, the one run this
	// stage takes the retired `agent.auth` out of a checkout for (#5124,
	// update_retired_auth_file.go); every other door names it as before. A
	// planning run writes nothing anywhere, so it names it as before too. lc
	// and remembered are the project and the checkouts the removal reads, the
	// same read the routing migration makes, and authEdits is the removals the
	// read decided on, made by the execution pass (say).
	authRemoval bool
	lc          *localcfg.Config
	remembered  map[string]string
	authEdits   []liftAuthEdit
}

// plan reads the world once per run.
func (s *liftStage) plan(ctx context.Context) (*liftPlan, error) {
	if !s.planned {
		s.planned = true
		s.p, s.err = liftPlanFor(ctx, s.e, s.e.lc, s.held)
	}
	return s.p, s.err
}

// liftPlanFor reads the store and the repositories and names what they still
// write. A bucket nobody can read is not a refusal of the run: it is reported
// as the skipped step it is, and the next update — or the launch, which reads
// the same folder and the same file at the same ref — is where the repository
// is met.
func liftPlanFor(ctx context.Context, e *initEngine, lc *localcfg.Config, held []string) (*liftPlan, error) {
	p := &liftPlan{}
	p.authRemoval = e != nil && e.r != nil && e.r.o.door == updateDoor.name && !e.r.o.planOnly
	if lc == nil {
		p.skip = "no project is selected, so there is no repository to read"
		return p, nil
	}
	p.lc = lc
	if p.authRemoval {
		p.remembered = rememberedCheckoutDirs(lc)
	}
	p.url = recordReadURL(lc)
	if p.url == "" {
		p.skip = "this installation declares no runs bucket, so no repository of it can be read: nothing is named"
		return p, nil
	}
	if fakeEndpointsOnGS(lc, p.url) {
		p.skip = fmt.Sprintf("the runs bucket (%s) is a fake endpoint, so no repository of it is read", p.url)
		p.skipUndone = true
		return p, nil
	}
	b, err := openRecordBucket(ctx, p.url)
	if err != nil {
		p.skip = fmt.Sprintf("the runs bucket (%s) could not be read, so this run names nothing: %s", p.url, oneLineCLI(err.Error()))
		p.skipUndone = true
		return p, nil
	}
	defer b.Close()

	store, err := readLiftStore(ctx, b)
	if err != nil {
		p.skip = fmt.Sprintf("the project's recipe store could not be read, so a recipe a repository keeps cannot be told from one the store already holds and this run names nothing: %s", oneLineCLI(err.Error()))
		p.skipUndone = true
		return p, nil
	}
	admits := liftProjectAdmits(ctx, e, lc, p)
	repos, patterns, err := liftRepositories(ctx, e, lc, admits)
	if err != nil {
		p.skip = fmt.Sprintf("the repositories this project can read could not be listed, so this run names nothing: %s", oneLineCLI(err.Error()))
		p.skipUndone = true
		return p, nil
	}
	p.nameUnlisted(patterns, repos)
	for _, r := range repos {
		if r.Throttled != nil {
			p.throttled = append(p.throttled, *r.Throttled)
		}
		if r.Unreadable != "" {
			p.unread = true
			continue
		}
		if slices.Contains(held, r.Repo) {
			p.lines = append(p.lines, r.Repo+": held for you in this run, so this run names nothing for it")
			continue
		}
		p.nameRepo(r, store)
	}
	return p, nil
}

// nameRepo prints what one repository's default branch still writes, nothing
// for a repository that writes none of it: one line per lifted key the file
// states, and PR5's lines for the recipes folder it still keeps.
func (p *liftPlan) nameRepo(r lift.Repo, store map[string]string) {
	named := false
	for _, note := range config.LiftedKeyNotes(r.Config) {
		p.lines = append(p.lines, r.Repo+": "+note.Why)
		named = true
	}
	// The retired keys of model-credentials-routing's release 2 (X2), named the
	// same way: update offers their removal from the checkout's file, which the
	// repository commits or does not. The sentence carries no path, so the line
	// leads with the key.
	//
	// `agent.auth` is this task's own on the update door (#5124): update takes
	// it out of the checkout's file itself and says what its value became, and
	// that line stands in for the note below for the repository it named; a
	// checkout the removal already took the key out of says nothing at all
	// (authOurs), because the note would promise a removal the update no longer
	// has to offer. Where this run has nothing of its own — the key is still in
	// the checkout and the routing table is not settled, so the key may not come
	// out yet — the note names it as every other door does
	// (update_retired_auth_file.go).
	authOurs := false
	if p.authRemoval {
		if line, edit, ours := p.removeRetiredAuth(r); ours {
			authOurs = true
			if line != "" {
				p.lines = append(p.lines, r.Repo+": "+line)
				named = true
			}
			if edit != nil {
				edit.line = len(p.lines) - 1
				p.authEdits = append(p.authEdits, *edit)
			}
		}
	}
	for _, n := range config.RetiredKeyNotes(r.Config, config.InRepo) {
		if authOurs && n.Path == retiredAuthKey {
			continue
		}
		p.lines = append(p.lines, r.Repo+": "+n.Path+" "+n.Why)
		named = true
	}
	if len(r.Recipes) > 0 {
		store := recipesStore{provider: r.Provider, repo: r.Repo, sums: store}
		for _, prob := range liftRecipeCleanupLines(r.Recipes, store) {
			p.lines = append(p.lines, r.Repo+": "+prob.Path+" "+prob.Message)
		}
		named = true
	}
	if named {
		p.named++
	}
}

// liftRecipeCleanupLines is PR5's diff (recipes_cleanup.go) over a default
// branch's tree instead of a checkout: the folder is a repository's own, and
// the one thing this stage edits in a working directory is the retired
// `agent.auth` (#5124), so the files come from the read this stage already made
// and the sentences are PR5's own — a
// file whose text the store holds is named with the name it is stored under,
// the removal is offered only where EVERY file is stored, and a file with no
// copy gets `fugaro recipes publish <file>` first, because it is then the only
// place that text exists. The store is read through PR5's own lookup
// (recipesStore.storedAs), so the two renderings cannot disagree about what is
// stored; the two sentences are written out here rather than shared, because
// that file is PR5's and XB2's and not this task's to change.
func liftRecipeCleanupLines(files []lift.RecipeFile, store recipesStore) []config.Problem {
	var lines []config.Problem
	stored := 0
	for _, f := range files {
		rel := recipe.RepoDir + "/" + f.Path
		name, _ := strings.CutSuffix(f.Path, ".yaml")
		// A file the store cannot hold — a name no recipe name is, a text
		// larger than a recipe may be — is one the diff offers `fugaro recipes
		// publish` for and never a removal: recipe.ReadRepoFile's own two
		// rules, applied to bytes that never touched a disk.
		sum := ""
		if recipe.NameRE.MatchString(name) && len(f.Data) <= recipe.MaxBytes {
			sum = recipe.Sum(f.Data)
		}
		if n, ok := store.storedAs(name, sum); ok {
			lines = append(lines, config.Problem{Path: rel, Message: "is in the project store as " + n})
			stored++
			continue
		}
		lines = append(lines, config.Problem{Path: rel, Message: "has no copy in the project store: run `fugaro recipes publish " + quoteWord(rel) + "` first"})
	}
	if len(files) > 0 && stored == len(files) {
		lines = append(lines, config.Problem{Path: recipe.RepoDir, Message: "every file here is in the project store: remove the folder with `git rm -r " + recipe.RepoDir + "`"})
	}
	return lines
}

// nameUnlisted prints D3306's two lines, one per admit pattern this run could
// not expand and one per repository it could not read: what they still write
// cannot be named here, and the fix is to list such a repository by name so
// that a later run can.
func (p *liftPlan) nameUnlisted(patterns []string, repos []lift.Repo) {
	for _, pat := range patterns {
		p.lines = append(p.lines, fmt.Sprintf("lift: %s admits repositories by pattern and is not a repository this run can read: list them by name in your project to have this run name what they still write", pluginwire.Printable(pat)))
	}
	for _, r := range repos {
		if r.Unreadable == "" || r.Throttled != nil {
			continue
		}
		p.lines = append(p.lines, fmt.Sprintf("lift: %s could not be read (%s), so this run cannot name what its default branch still writes", pluginwire.Printable(r.Repo), oneLineCLI(r.Unreadable)))
	}
}

// detail is the stage's own one-line sentence: how many repositories this run
// found still writing what this release refuses, or that it found none.
func (p *liftPlan) detail() string {
	if p.named == 0 {
		return "no repository this project lists still writes a lifted key or keeps .fugaro/recipes/"
	}
	return fmt.Sprintf("%d %s still write a lifted key or keep .fugaro/recipes/", p.named, plural(p.named, "repository", "repositories"))
}

// readLiftStore is the project's recipe store as the cleanup diff reads it:
// each object's name and the hex sha256 of its bytes, which is how the diff
// tells a stored file from one that is not there (D3303).
func readLiftStore(ctx context.Context, b *blobx.Bucket) (map[string]string, error) {
	out := map[string]string{}
	it := b.Bucket.List(&blob.ListOptions{Prefix: recipe.ObjectPrefix})
	for {
		obj, err := it.Next(ctx)
		if errors.Is(err, io.EOF) {
			return out, nil
		}
		if err != nil {
			return nil, err
		}
		if obj.IsDir {
			continue
		}
		rctx, cancel := context.WithTimeout(ctx, layerBucketTimeout)
		data, _, rerr := b.ReadMaxStrict(rctx, obj.Key, recipe.MaxBytes)
		cancel()
		if rerr != nil {
			return nil, fmt.Errorf("reading %s: %w", obj.Key, rerr)
		}
		name := strings.TrimSuffix(strings.TrimPrefix(obj.Key, recipe.ObjectPrefix), ".yaml")
		if name != "" {
			out[name] = recipe.Sum(data)
		}
	}
}

// liftProjectAdmits is the published policy's admitted repositories: the
// concrete names among them are further repositories to read (D3306), and the
// rest are the patterns the line above names. A database that is declared and
// cannot be read is said out loud and leaves the admits empty rather than
// taking them for nothing.
func liftProjectAdmits(ctx context.Context, e *initEngine, lc *localcfg.Config, p *liftPlan) []string {
	if lc.Budget == nil || lc.Budget.RTDBURL == "" {
		return nil
	}
	_, db, err := budgetDBFor(ctx, lc)
	if err != nil {
		p.lines = append(p.lines, fmt.Sprintf("lift: the budget database could not be read (%s), so this run reads only the repositories this machine's config lists", oneLineCLI(err.Error())))
		return nil
	}
	doc, found, perr := projectpolicy.ReadCarriedForward(ctx, db)
	if perr != nil || !found || doc == nil {
		return nil
	}
	return doc.AllowRepos
}

// readLiftRepositories is M1's repofiles.Read adapted to C2's picture of a
// repository: the repositories this project can name — the local config's, and
// every concrete owner/name in the published admits — read at their default
// branch, and every admit this reader could not expand answered as a pattern
// (D3306, R12). A read that failed is the repository's own one-line reason and
// never the caller's error, so a project with one unreachable repository still
// names what the others write.
//
// The read is the run's own (readOnce), except in a coding agent's session,
// where that one is refused and lift reads its whole list through its own opener.
func readLiftRepositories(ctx context.Context, e *initEngine, lc *localcfg.Config, admits []string) ([]lift.Repo, []string, error) {
	in := repofiles.Input{Admits: admits}
	for name, r := range lc.Repos {
		in.Repos = append(in.Repos, repofiles.Listed{Repo: name, Provider: r.Provider})
	}
	agent := refuseKeyReadInAgent(os.Getenv, enrolledReadCommand, enrolledReadWhat) != nil
	if !agent {
		// The memo is keyed by the name the enrolled read uses, and its entry
		// answers every later step, so it is read with their extra paths.
		for i := range in.Repos {
			in.Repos[i].Repo = enrolledRepoName(in.Repos[i].Repo)
		}
		in.ExtraPaths = enrolledExtraPathsFor(updateExtraPaths)
	}
	slices.SortFunc(in.Repos, func(a, b repofiles.Listed) int { return strings.Compare(a.Repo, b.Repo) })
	// With no opener Read answers the list it would read.
	list, patterns, err := repofiles.Read(ctx, repofiles.Input{Repos: in.Repos, Admits: in.Admits}, nil)
	if err != nil {
		return nil, nil, err
	}
	out := make([]lift.Repo, 0, len(list))
	// Lift is advisory: after the first throttle it fetches nothing more, and
	// only names what the run already holds.
	if agent {
		in.StopOnThrottle = true
		if len(list) > 1 {
			in.Progress = e.readingRepos
			defer e.readingDone()
		}
		read, _, err := repofiles.Read(ctx, in, liftOpener(ctx, e, lc))
		if err != nil {
			return nil, nil, err
		}
		for _, r := range read {
			out = append(out, liftRepo(r))
		}
		return out, patterns, nil
	}
	open := enrolledReadOpener(&cloudEnv{lc: lc, enrolledInRun: true})
	var throttled *time.Time
	for _, l := range list {
		if throttled != nil && !e.reposState.holds(l.Repo) {
			out = append(out, lift.Repo{Repo: l.Repo, Provider: l.Provider, Unreadable: "not read: rate limit", Throttled: throttled})
			continue
		}
		one, _, err := e.reposState.readOnce(ctx, repofiles.Input{Repos: []repofiles.Listed{{Repo: l.Repo, Provider: l.Provider}}, ExtraPaths: in.ExtraPaths}, open)
		if err != nil {
			return nil, nil, err
		}
		r := liftRepo(one[0])
		if r.Throttled != nil {
			throttled = r.Throttled
		}
		out = append(out, r)
	}
	return out, patterns, nil
}

// liftRepo is one read repository in C2's picture.
func liftRepo(r repofiles.Repo) lift.Repo {
	lr := lift.Repo{Repo: r.Repo, Provider: r.Provider, Config: r.YAML, Branch: r.Branch, Unreadable: r.Unread}
	if r.Throttle != nil {
		lr.Throttled = &r.Throttle.Until
	}
	for _, f := range r.Recipes {
		lr.Recipes = append(lr.Recipes, lift.RecipeFile{Path: f.Path, Data: f.Data})
	}
	return lr
}

// liftOpener is the provider this stage reads repositories through: the same
// credential path every other read of a repository this command makes takes
// (followUpsRepoSpec, repoProviderEnv, the catalog build's own opener),
// resolved per repository because the App ID and the secret are the
// repository's own. A failure here is a failure to open that one repository,
// which repofiles records as the repository's unreadable reason.
func liftOpener(ctx context.Context, e *initEngine, lc *localcfg.Config) gitprov.Opener {
	r := e.r
	tokens := sharedPersonTokens(catalogDockerfileRead)
	return func(ctx context.Context, kind, repo string) (gitprov.Provider, []string, error) {
		rs, err := followUpsRepoSpec(lc, repo, kind, os.Getenv)
		if err != nil {
			return nil, nil, err
		}
		provEnv, _, err := repoProviderEnv(ctx, r.stageDetail(), lc, rs, os.Environ(), liftKeyRead, os.Getenv,
			r.stdinTerminal(), nodePolicy(ctx, &r.policy, lc))
		if err != nil {
			return nil, nil, err
		}
		serviceURL := repoServiceURL(lc, rs.Name)
		open, err := openRepoProviderAs(openCatalogProvider, provEnv, serviceURL, tokens(serviceURL), func(s string) {
			fmt.Fprintf(r.stageDetail(), "fugaro: warning: %s\n", s)
		})
		if err != nil {
			return nil, nil, err
		}
		return open(ctx, kind, repo)
	}
}

// say makes the plan's removals and prints every line, once. An applying run
// prints in the execution pass, once the repository stage has held what it
// could not finish, so a held repository is left out of the lines; a plan-only
// run has no execution pass and prints them in its preview, and it has no
// removal to make (authRemoval is an applying update run's alone).
func (s *liftStage) say(p *liftPlan) {
	if s.said {
		return
	}
	s.said = true
	p.applyAuthEdits()
	s.e.sayThrottle(p.throttled)
	// Each line is the person's to act on in a repository, so the update
	// screen keeps it rather than the log alone (D4444).
	for _, ln := range p.lines {
		fmt.Fprintln(s.e.r.screen(), ln)
	}
}

// executing is whether this check is the run's execution pass. The repository
// stage holds a repository during its apply, which is after the preview has
// read the world, so the plan the preview would print names what a repository
// this run will hold still writes. The preview pass prints nothing and the
// execution pass prints the final lines; a plan-only run has no execution pass
// and its preview is the run, so it prints there (UR5).
func (s *liftStage) executing() bool {
	return s.e.previewed != nil || s.e.r.o.planOnly
}

// Check names what the repositories still write and answers Done — the whole
// of what this stage writes is the retired key's checkout edit, which say makes
// in the pass that executes — or Skipped where it could not read the world at
// all, which leaves the step this stage was run for owed rather than answered
// (Undone).
func (s *liftStage) Check(ctx context.Context) (initflow.Status, error) {
	p, err := s.plan(ctx)
	if err != nil {
		return initflow.Status{}, err
	}
	if p.skip != "" {
		return initflow.Status{State: initflow.Skipped, Detail: p.skip, Undone: p.skipUndone, Idle: !p.skipUndone}, nil
	}
	if s.executing() {
		s.say(p)
	}
	return initflow.Status{State: initflow.Done, Detail: p.detail()}, nil
}

// Plan is the view's own line. The lines went out in the check above and are
// not said twice, and the stage applies nothing: the checkout edit is the
// check's own, in the pass that executes.
func (s *liftStage) Plan(ctx context.Context, _ initflow.Env) (initflow.Plan, error) {
	p, err := s.plan(ctx)
	if err != nil {
		return initflow.Plan{}, err
	}
	if p.skip != "" {
		return initflow.Plan{NothingToDo: true, Detail: p.skip}, nil
	}
	return initflow.Plan{NothingToDo: true, Detail: p.detail()}, nil
}

// Apply is the interface's own: the step has nothing left for an apply, the
// checkout edit having been made by the check, so the loop never reaches this —
// the check answers Done, and Done is settled without an apply.
func (s *liftStage) Apply(ctx context.Context, _ initflow.Env) (initflow.Outcome, error) {
	p, err := s.plan(ctx)
	if err != nil {
		return initflow.Outcome{}, err
	}
	return initflow.Outcome{Detail: p.detail()}, nil
}

// Verify reads back nothing: the checkout edit is the person's to review in
// git, not a state this stage holds.
func (s *liftStage) Verify(context.Context) error { return nil }
