package cli

import (
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/repofiles"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// openRepoJobFiles is how this step opens a repository in a coding agent's
// session under the managed gate: the project's own provider settings, the way
// every other read of a repository's files opens one (repofiles). It is a
// variable for the reason openSurveyProvider and openFollowUpsProvider are:
// the tests hand it a provider that answers without a network.
var openRepoJobFiles = OpenProvider

const jobFilesRead = "reading a repository's job files"

// update_jobimages.go is the missing half of the owner's rule of 2026-11-24:
// `fugaro image map set acme/app entry` and `fugaro update` published the map,
// and the repository's own job kept the entry it had been deployed on, because
// a plain update converges the installation and the checkout it runs in and
// never another repository's root. Moving that job took a second command, run
// from that repository's checkout, which is what the HARD RULE ("update is the
// whole upgrade") forbids.
//
// So this step: every enrolled repository is read at its default branch through
// the git provider (repofiles, no checkout and no working tree), what its
// workflows' jobs should run is resolved by the same resolver a deploy uses
// (infra.Repo over the same Inputs the --repo engine assembles for it), and a
// job whose deployed image is not that one is moved through the Cloud Run Admin
// API -- the call `fugaro image refresh` already moves a clone workflow's job
// with. No Terraform runs here: the repository roots stay the --repo engine's,
// and this step is what makes a deployed job agree with the images the
// project's map now names.
//
// The list is the project's enrolled list and not this machine's config
// (spec §Requirement 2, D3476): every repository the project admits is checked,
// and each read is the installation's credentials service's own mint
// (enrolledProvider), so no App key and no token of the operator's is used.
// There is one exception, and it is the session: in a coding agent's session
// under the managed gate the enrolled read answers nothing, so the step keeps
// this machine's own config list and reads it through the service all the same
// (F38).
//
// It is a best-effort step of the converge's tail, beside backfillRunSummary and
// reindexRunIndex, and it never fails an update (the HARD RULE): a repository
// nobody could read, a spec that cannot be resolved, a job that is not
// deployed, an API call the project refuses — each is one line, and the next
// `fugaro update` tries again. Nothing here builds an image either: an entry
// whose image the registry does not hold yet is the build's to make, and a job
// moved onto one that is not there would die at its first run instead of being
// told.
//
// It asks no confirmation, and that is the policy rather than an omission
// (CLAUDE.md: a command asks for nothing, docs/no-prompt-policy/): what a
// person would be confirming is the map they edited themselves, and a second
// command that asks it is the defect this step removes. It is not a Terraform
// plan, so the managed gate has no document to judge and none is invented for
// it.
func (e *initEngine) reconcileRepoJobs(ctx context.Context) {
	r, o := e.r, e.r.o
	// The door first, as in backfillRunSummary and reindexRunIndex: this is the
	// upgrade's step, and the hook the doors share is the end of the converge
	// (init_stages.go's outcome). `fugaro setup` creates an installation, and
	// an installation it has just created has no repository job anywhere.
	if o.doorName() != updateDoor.name || o.planOnly || o.forget || o.printVars {
		return
	}
	lc := e.lc
	if lc == nil || e.r.res.Outputs == nil {
		return
	}
	// Then the session, the rule the steps beside it keep: what this step does
	// is a cloud write, and a coding agent's session under a marker `--yes`'s
	// help promises it "changes nothing outside this machine". The gate's
	// exception is D1016's — where the marks say the project is managed, the
	// session IS the run that converges the installation.
	gated := agentMarker(os.Getenv, r.stdinTerminal()) != ""
	if gated && !r.gateUnderway() {
		return
	}
	repos := e.jobRepos(ctx, gated)
	if len(repos) == 0 {
		return
	}
	node, found, readErr := repoPolicyRead(ctx, lc)
	policy := repoPolicyInput(lc, node, found, readErr)
	c, cerr := newInitClients(ctx, lc)
	if cerr != nil {
		r.warn(safetext.Screen("no repository job was checked: " + oneLineCLI(cerr.Error())))
		return
	}
	unread := 0
	causes := map[string]bool{}
	for _, repo := range repos {
		if !repo.Read() {
			unread++
			causes[repo.Unread] = true
			continue
		}
		if _, err := e.moveRepoJobImages(ctx, c, policy, repo); err != nil {
			r.warn(safetext.Screen(fmt.Sprintf("%s: its jobs were not checked (%s)", repo.Repo, oneLineCLI(err.Error()))))
			unread++
			causes[""] = true
		}
	}
	// One line for what could not be read, never one per repository: a project
	// with a repository this machine cannot reach is an ordinary project, and a
	// sentence per one of them is the paragraph this release took out of the
	// update's account.
	if unread > 0 {
		r.warn(jobImagesUnreadLine(unread, len(repos), causes))
	}
}

// jobRepos is the repositories this step moves jobs for.
//
// Outside a coding agent's session they are the project's enrolled list
// (e.repos, C1's reader): the same list every other stage of the update reads,
// memoized with them, so a repository this machine's config does not list --
// one the published allow-list admits -- has its jobs checked too, and each
// repository is opened with the installation's credentials service's read mint
// rather than a credential of this machine's (enrolledProvider, D3343).
//
// Under the managed gate in a coding agent's session the step keeps this
// machine's own config list and still reads through the service: the owner's
// ruling that F38 wins over D3352, because `fugaro update` runs whole there.
func (e *initEngine) jobRepos(ctx context.Context, gated bool) []repoView {
	if gated {
		return e.checkoutJobRepos(ctx)
	}
	views, _ := e.repos(ctx)
	return views
}

// checkoutJobRepos is this machine's own repositories, read through the
// credentials service (serviceRepoOpener, no key): it is the gated session's
// list alone (jobRepos), and it answers a view per repository so the two paths
// share the loop below. No agent guard here: F38, the owner's ruling.
func (e *initEngine) checkoutJobRepos(ctx context.Context) []repoView {
	lc := e.lc
	if len(lc.Repos) == 0 {
		return nil
	}
	open := serviceRepoOpener(lc, openRepoJobFiles, jobFilesRead, func(msg string) { e.r.warn(msg) })
	listed := make([]repofiles.Listed, 0, len(lc.Repos))
	for _, name := range slices.Sorted(maps.Keys(lc.Repos)) {
		listed = append(listed, repofiles.Listed{Repo: name, Provider: lc.Repos[name].Provider})
	}
	in := repofiles.Input{Repos: listed}
	if len(listed) > 1 {
		in.Progress = e.readingRepos
		defer e.readingDone()
	}
	repos, _, err := repofiles.Read(ctx, in, open)
	if err != nil {
		return nil
	}
	out := make([]repoView, 0, len(repos))
	for _, repo := range repos {
		v := repoView{Repo: repo.Repo, Provider: repo.Provider, YAML: repo.YAML}
		switch {
		case repo.Unread != "":
			v.Unread = unreadReason(repo.Unread)
		case len(repo.YAML) == 0:
			v.Unread = unreadReason("no fugaro.yaml on the default branch")
		}
		out = append(out, v)
	}
	return out
}

// moveRepoJobImages moves every job of one repository whose deployed image is
// not the image its workflow resolves to. It answers how many it moved, and an
// error only for the repository as a whole — its file, its spec, one call to
// the API — never for a workflow: a workflow whose job is not there is a
// repository nobody deployed, which is not an error here.
func (e *initEngine) moveRepoJobImages(ctx context.Context, c *infra.Clients, policy *projectpolicy.Policy, repo repoView) (int, error) {
	lc := e.lc
	provider := repo.Provider
	cfg, problems := parseCheckoutFugaroYAML(ctx, repo.YAML, selectedProjectConfig(ctx))
	if cfg == nil {
		why := "its fugaro.yaml is not valid"
		if len(problems) > 0 {
			why = oneLineCLI(problems[0].String())
		}
		return 0, fmt.Errorf("%s", why)
	}
	if cfg.Project != "" && cfg.Project != lc.Name {
		return 0, fmt.Errorf("its fugaro.yaml names another project")
	}
	// A repository a deployed profile admits runs on the project's shared jobs
	// (M6, D2312): it has no per-repository job for this step to move, and the
	// entry its workflows resolve to reaches its runs through the shared job
	// the profile deploys.
	if shared, err := infra.SharedRepoIn(ctx, e.r.bbProjects(lc), policy, provider, repo.Repo); err != nil || shared {
		return 0, err
	}
	sets := config.SetsGitBaseBranch(repo.YAML)
	spec, err := infra.Repo(infra.Inputs{LC: lc, Repo: repo.Repo, Cfg: cfg, FileSetsBaseBranch: &sets, Installation: *e.r.res.Outputs, Policy: policy, Projects: e.r.bbProjects(lc)})
	if err != nil {
		return 0, err
	}
	owner := infra.CheckJobOwner{Repo: spec.Name, Label: spec.Label}
	moved := 0
	for _, wf := range slices.Sorted(maps.Keys(spec.Workflows)) {
		ws := spec.Workflows[wf]
		if ws.Job == "" || ws.Image == "" {
			continue
		}
		u, err := infra.PlanWorkflowJob(ctx, c, lc.GCPProject, lc.Region, ws.Job, wf, ws.Image, owner)
		switch {
		case err != nil:
			return moved, err
		case u == nil || !u.Changes():
			continue
		}
		if err := infra.ApplyWorkflowJob(ctx, c, u); err != nil {
			return moved, err
		}
		e.r.note(jobImageLine(repo.Repo, wf, u.OldImage(), u.NewImage()))
		moved++
	}
	return moved, nil
}

// jobImageLine is the one line a moved job leaves: which entry the job runs
// now, and which it ran. Only the image's own name is printed — the registry,
// the project and the repository are the same on both sides, and a line a
// person reads is not the place for them.
func jobImageLine(repo, workflow, oldImage, newImage string) string {
	return fmt.Sprintf("%s %s: job image %s -> %s", pluginwire.Printable(repo), workflow,
		pluginwire.Printable(imageTail(oldImage)), pluginwire.Printable(imageTail(newImage)))
}

// imageTail is an image's last path segment, the entry's own name with its
// tag.
func imageTail(ref string) string {
	if i := strings.LastIndex(ref, "/"); i >= 0 {
		return ref[i+1:]
	}
	return ref
}

// unreadReason is the reason a view that could not be read carries, as
// repoView promises it: one printable line, bounded. The reason is
// repository-controlled text (a parse's own sentence about the file it read),
// and a stage may print it without newRepoLine -- in a notice, or in doctor's
// row -- so it goes through newRepoLine's own two passes here. U2's reader
// makes the same text safe inline (enrolledView).
func unreadReason(s string) string { return pluginwire.Printable(oneLine(s)) }

// jobImagesUnreadLine is the one line for the repositories not checked: it names
// the cause when every one of them shares one.
func jobImagesUnreadLine(unread, total int, causes map[string]bool) string {
	if len(causes) == 1 {
		for c := range causes {
			if c != "" {
				return safetext.Screen(fmt.Sprintf("%d of %d not checked: %s", unread, total, c))
			}
		}
	}
	return fmt.Sprintf("%d of %d repositories were not checked: a job of theirs may still run an image this project no longer maps to it", unread, total)
}
