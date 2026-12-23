package cli

import (
	"context"
	"errors"
	"fmt"
	"reflect"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/report"
)

// The repository stage (stage 9, design §3.6): onboards the checkout's
// repository by running today's fugaro update engine as the last step
// of the converge. It applies only when the checkout's default branch has a
// valid fugaro.yaml naming this project (/fugaro:setup writes it, and its
// pull request has to be merged first: the runs read fugaro.yaml from the
// default branch, and the first image build clones it); otherwise it is
// skipped with the reason and the next step. Everything the engine does is
// the engine's own, flags and confirmations included (the first image
// build's typed, billable confirmation, --yes, --no-build): the stage only
// asks for the GitHub App's ID first when the engine will need it.

// repositoryStage is stage 9: the update engine, run for the checkout.
type repositoryStage struct {
	*engineStage
	tg     *repoTarget
	st     initflow.Status
	warned bool
	// ledger is the stage's account of the repositories it read: one line per
	// repository and the set it could not finish (initflow.Ledger). The loop
	// reads both off the stage (RepoReporter, HeldReporter) and hands the held
	// set to every stage after this one, so a repository this run refused is
	// one they leave exactly as it was (D3644).
	ledger *initflow.Ledger
	// notOnboarding is the wizard's first-repository question answered no at
	// the start of the run (W3.4): this repository is left as it is, so this
	// stage has nothing to do and nothing to ask for — it says so in its own
	// line, unlike the stages before it, which take the same answer through
	// the engine's declined set and report needs-you (gateEarly's declineRepo).
	notOnboarding bool
	// onboards is the repository whose entry this run made before the stage
	// (makeOnboardingRepoEntry): the installation stage writes it, so the
	// stage's own writes cannot show it was added.
	onboards string
}

func newRepositoryStage(e *initEngine) *repositoryStage {
	s := &repositoryStage{ledger: &initflow.Ledger{}}
	s.engineStage = &engineStage{e: e, name: initflow.Repository, isolate: true,
		skip: func() string { return "" }, // Check decides, below
		run: func(ctx context.Context) error {
			if err := e.environment(); err != nil {
				return err
			}
			s.resolve(ctx)
			if s.tg != nil {
				if err := e.r.repoEngine(ctx, ".", e.bin, true); err != nil {
					// A repository the engine could not finish is held, never
					// the project: its own line says which and why, and every
					// stage behind this one leaves it as it was (D3644). The
					// refusal is the owner's to clear, so it is a needs-you
					// stop rather than a failure of the run — and a failure is
					// what would stop the stages that converge the project's
					// other repositories.
					if !repoRefusalHolds(err) {
						return err
					}
					s.hold(s.tg.repo, oneLineCLI(err.Error()))
					var ny *initflow.NeedsYouError
					if errors.As(err, &ny) {
						// The engine's own step for the user (a billable first
						// build parked for a terminal) already says what to run:
						// keep it rather than replacing it with the hold's own
						// line, which names the door and not the step.
						return err
					}
					return &initflow.NeedsYouError{Left: heldLeft(s.e.r.o, s.ledger.Holds())}
				}
				return nil
			}
			if !s.walks() || !s.covers() {
				return nil
			}
			if err := e.r.retireEnrolledRoots(ctx, e, s.ledger); err != nil {
				return err
			}
			if held := s.ledger.Holds(); len(held) > 0 {
				// The walk holds one repository and converges the rest, so the
				// run has something left for the owner.
				return &initflow.NeedsYouError{Left: heldLeft(s.e.r.o, held)}
			}
			return nil
		},
		// A repository a deployed profile admits is enrolled with no
		// repository-level Terraform (M7, D2312), and the engine records that
		// as its own line: without this the stage would report "No changes"
		// for a run that wrote the local config and the project's records,
		// which is exactly what the installation stage's new-machine run uses
		// this hook for. Empty on every path that applied a root, where the
		// stage's own outcome is the apply's.
		did:  func() string { return e.r.enrolmentNote },
		left: promptLeft(initflow.Repository, "in the checkout, run the command below: it asks you nothing and each apply goes ahead", e.r.o.doorName()),
	}
	return s
}

// RepoLines is what this run said about each repository it read (RepoReporter):
// one line per repository, and the held ones carry the contract's own needs-you
// state with the reason (D3644).
func (s *repositoryStage) RepoLines() []initflow.RepoLine { return s.ledger.RepoLines() }

// Holds is the repositories this run could not finish (HeldReporter): the loop
// carries them into the stage's result and hands them to every stage after this
// one, so a repository this run refused is one they leave as it was (D3644).
func (s *repositoryStage) Holds() []string { return s.ledger.Holds() }

// Note is what the walk did for the repositories it did not hold (StageNote):
// a stage that reported lines says only how each repository was left, and the
// walk's own sentence — how many of the project's enrolled repositories have
// had their own root retired — would otherwise be the one thing a held
// repository hides, in the run where it matters most.
func (s *repositoryStage) Note() string { return s.e.r.enrolmentNote }

// hold is the stage's own holdRepo: the stage reads its refusals from more
// than one place (Check's two arms, authorize's, the engine's), and the same
// repository reached twice is one line and one entry (Ledger.Hold).
func (s *repositoryStage) hold(repo, why string) { holdRepo(s.ledger, repo, why) }

// heldLeft is the one step a run that held a repository leaves the owner: the
// lines above name each held repository and why, and the door is what clears
// them, once each line is answered. It is one step and not one per repository,
// and it is what lets a held repository end the run non-zero: a hold with
// nothing left would settle the stage "done" and exit zero, which is the one
// thing a held repository must never do (D3644, R5).
func heldLeft(o *initOptions, held []string) initflow.Left {
	return initflow.Left{Stage: initflow.Repository, Kind: initflow.LeftCommand,
		Text: fmt.Sprintf("%d %s held for you: clear each line above, then run the command below",
			len(held), plural(len(held), "repository is", "repositories are")),
		Commands: []string{selfCommand() + " " + o.doorName()}}
}

// repoRefusalHolds is whether a refusal the repository engine returned is one
// this repository is held for rather than a failure of the run (D3644): the
// engine's own step for the user (a billable first build parked for a
// terminal, an App ID the gate needs) and a read of this repository that did
// not answer (a 403 listing its jobs or executions, a root that would not
// plan). A refusal about a document that must be fixed before any repository
// can be converged — the machine's local config, a spec that cannot be
// composed — stays the run's failure: holding every repository for it would
// name one hole once per repository and converge none of them.
func repoRefusalHolds(err error) bool {
	var ny *initflow.NeedsYouError
	if errors.As(err, &ny) {
		return true
	}
	var ee *ExitError
	return !errors.As(err, &ee) || ee.Code != ExitUserError
}

// holdRepo records one repository a stage could not finish, once: the
// repository stage's own refusals and the whole-project walk's per-repository
// errors both leave a repository the owner must clear, and both must leave
// exactly one line about it (initflow.Ledger.Hold).
func holdRepo(l *initflow.Ledger, repo, why string) {
	if repo == "" || slices.Contains(l.Holds(), repo) {
		return
	}
	l.Hold(repo, oneLineCLI(why))
}

// walks is whether this run is the one UO2's whole-project walk belongs to:
// `fugaro update`, which is the command that owns a project whole, and never a
// reading run. `fugaro setup` does not walk — it is a first run whose plan the
// operator reads before anything exists, and every later run of the project is
// an update — and the wizard's own note about enrolling a repository from a
// checkout is the setup door's (asksEnrolNote), which is why the walk is asked
// for here rather than by the door's name alone.
func (s *repositoryStage) walks() bool {
	o := s.e.r.o
	return o.doorName() == updateDoor.name && !o.planOnly && !o.forget && !o.printVars
}

// covers is whether the walk takes this stage's place at the checkout the run
// is in: it does when that checkout has nothing left for the user, and when
// all that is left is a working tree that is not the default branch's, which
// the walk never reads (it reads every repository at its own default branch).
// A checkout whose default branch's fugaro.yaml is not valid is the user's to
// fix and is reported exactly as it was before UO2 (#1836, D5): the stage is
// left and the walk waits for a run whose checkout is sound. A skipped one (no
// checkout, no origin, no default branch to read) has nothing for the user,
// and every enrolled repository is what the walk is for.
//
// A checkout on another branch used to stop the stage and, behind it, every
// stage the loop holds back (the images among them): one repository's branch
// left a whole installation on its old job image.
func (s *repositoryStage) covers() bool {
	return s.st.State != initflow.NeedsYou || s.wrongBranch()
}

func (s *repositoryStage) wrongBranch() bool {
	return s.st.State == initflow.NeedsYou && s.st.Left != nil && strings.HasPrefix(s.st.Left.Text, switchLeftPrefix)
}

func (s *repositoryStage) resolve(ctx context.Context) {
	if s.tg == nil && s.st == (initflow.Status{}) {
		var repo string
		s.tg, repo, s.st = resolveRepoTarget(ctx, s.e.lc.Name)
		if s.tg != nil {
			// The checkout stage drops its cloud step for one repository only
			// (initEngine.repoStopRepo), and every needs-you stop this stage raises
			// for a resolved target is about that target: Check's two arms, the
			// App ID authorize refuses (a missing GitHub App ID), and the loop's
			// own agent refusal. Setting it here is why each of those is a
			// per-repository stop and not one for every repository.
			s.e.repoStopRepo = s.tg.repo
		} else if s.st.State == initflow.NeedsYou {
			// resolveRepoTarget returns no target for a refusal at the checkout
			// itself, and the repository it read (its second value) is what
			// names it. The stage never reads the working directory itself: R10
			// lets the read live in resolveRepoTarget alone.
			s.e.repoStopRepo = repo
		}
		if s.tg == nil && s.e.r.o.githubAppID != "" && !s.warned && !(s.walks() && s.covers()) {
			s.warned = true
			s.e.r.warn("--github-app-id is not used: the repository stage is " + string(s.st.State) + " (" + oneLineCLI(s.st.Detail) + ")")
		}
	}
}

// Missing is --github-app-id when the engine will need it and the local
// config does not hold it, for --non-interactive's one list of flags. A
// repository that is not the project's yet is never asked about here: its
// stage is needs-you, with the --onboard-repo line.
func (s *repositoryStage) Missing() []string {
	s.resolve(context.Background())
	if s.tg == nil || !s.tg.needsAppID(s.e.lc, s.e.r.o) {
		return nil
	}
	if st, err := s.e.authState(s.tg.origin); err != nil || st != authOK {
		return nil
	}
	return []string{appIDFlag}
}

func (s *repositoryStage) Check(ctx context.Context) (initflow.Status, error) {
	s.resolve(ctx)
	if s.tg == nil {
		// UO2 (D3421): an update that is not in a checkout covers the whole
		// project — every repository the project enrols, read at its own
		// default branch, and each one's own root retired once a shared-job
		// profile admits it. A run that does not walk (the wizard's, a
		// reading one), and a checkout that is the user's to fix, reports the
		// target's own refusal, unchanged — and so does a project that enrols
		// no repository at all: the walk would cover nothing, and the record
		// singles this stage's skip out among the steps a skip answers, so a
		// skip is what it has to stay (D1574, applyStepAnswered). The read is
		// the walk's own and memoized (e.repos), so this check and the run
		// below see one list.
		if !s.walks() || !s.covers() {
			return s.st, nil
		}
		if views, _ := s.e.repos(ctx); len(views) == 0 {
			return s.st, nil
		}
		return initflow.Status{State: initflow.Todo, Detail: "covers every enrolled repository: each one's own root is retired once a shared-job profile admits it"}, nil
	}
	repo := pluginwire.Printable(s.tg.repo)
	if s.notOnboarding {
		// The run asked and the answer was no: nothing is onboarded and
		// nothing is left for the user (W3.4). The stage is skipped, so
		// nothing after it waits for it.
		return initflow.Status{State: initflow.Skipped, Detail: notOnboardingDetail(s.tg.origin), Idle: true}, nil
	}
	switch a, err := s.e.authState(s.tg.origin); {
	case err != nil:
		return initflow.Status{}, err
	case a == authAsk:
		return initflow.Status{State: initflow.Todo, Detail: "onboards " + repo + ", which is not the project's yet: the gate confirms it with the person at the terminal"}, nil
	case a == authNeeded && !s.e.r.o.enrolling():
		// A door that does not enrol leaves one line naming the door that
		// does, and never the typed question: there is nothing for this run to
		// type (D5). It is the stage's own stop and not a held repository: what
		// the repository is missing is the project's name for it, which no
		// stage behind this one can supply, and the checkout stage already runs
		// its one step past it for the project's other repositories
		// (repositoryStopped).
		lf := enrolLeft(s.e.r.o.doorName())
		return initflow.Status{State: initflow.NeedsYou, Detail: unknownDetailNotEnrolled(s.e.lc.Name, s.tg.origin, s.e.r.o.doorName()), Left: &lf}, nil
	case a == authNeeded:
		lf := onboardLeft(s.tg.origin, s.e.r.o.doorName())
		return initflow.Status{State: initflow.NeedsYou, Detail: unknownDetail(s.e.lc.Name, s.tg.origin, convergeOptIn(s.e.lc, s.tg.origin)), Left: &lf}, nil
	}
	return initflow.Status{State: initflow.Todo, Detail: "onboards " + repo + "; plans when applied"}, nil
}

// authorize is the gate and then the App ID, before the engine's first
// cloud call: a repository the project does not list is typed in (or was
// opted in by --onboard-repo); the GitHub App's ID is asked once, then held
// in the run's options and recorded in the local config by the engine when it
// succeeds. Without a terminal either is the user's to do.
func (s *repositoryStage) authorize(ctx context.Context, env initflow.Env) error {
	s.resolve(ctx)
	e := s.e
	if s.tg == nil {
		return nil
	}
	switch a, err := e.authState(s.tg.origin); {
	case err != nil:
		return err
	case a == authNeeded && !e.r.o.enrolling():
		return &initflow.NeedsYouError{Left: enrolLeft(s.e.r.o.doorName())}
	case a == authNeeded || (a == authAsk && !env.Interactive):
		return &initflow.NeedsYouError{Left: onboardLeft(s.tg.origin, s.e.r.o.doorName())}
	case a == authAsk:
		ok, err := e.confirmRepo(s.tg.root, s.tg.origin)
		if err != nil {
			return err
		}
		if !ok {
			return &initflow.NeedsYouError{Left: onboardLeft(s.tg.origin, s.e.r.o.doorName())}
		}
	}
	if !s.tg.needsAppID(e.lc, e.r.o) {
		return nil
	}
	if !env.Interactive || !e.r.canAsk() {
		s.hold(s.tg.repo, "the GitHub App's ID for "+pluginwire.Printable(s.tg.repo)+" is not recorded here, and this run cannot ask for it")
		return &initflow.NeedsYouError{Left: initflow.Left{Stage: initflow.Repository, Kind: initflow.LeftCommand,
			Text: selfCommand() + " " + e.r.o.doorName() + " --github-app-id <id>"}}
	}
	id, err := e.r.askValue(wizardAsk{
		label: "GitHub App ID for " + pluginwire.Printable(s.tg.repo),
		hint:  "a number, not a secret; on the App's settings page",
		def:   anyStoredAppID(e.lc),
	}, valueSpec{what: "the GitHub App ID for " + pluginwire.Printable(s.tg.repo), flag: "--github-app-id"}, func(v string) error {
		if !appIDRE.MatchString(v) {
			return errors.New("a GitHub App ID is 1 to 20 digits")
		}
		return nil
	})
	if err != nil {
		// A question nobody answered is not a refusal: the question is still
		// open, so the repository is held for the owner and the run goes on to
		// the others (noAnswerError; wizardStage.answer).
		var na *noAnswerError
		if errors.As(err, &na) {
			s.hold(s.tg.repo, na.Error())
			return &initflow.NeedsYouError{Left: initflow.Left{Stage: initflow.Repository,
				Kind: initflow.LeftPrompt, Text: na.Error()}}
		}
		return err
	}
	e.r.o.githubAppID = id
	return nil
}

func (s *repositoryStage) Plan(ctx context.Context, env initflow.Env) (initflow.Plan, error) {
	if err := s.authorize(ctx, env); err != nil {
		return initflow.Plan{}, err
	}
	p, err := s.engineStage.Plan(ctx, env)
	if err != nil {
		return p, err
	}
	// A repository a deployed profile admits has no Terraform plan to report
	// (M7): what the apply would do is the enrolment the engine recorded, and
	// a plan line that said nothing would leave the run's own review screen
	// showing no change for the repository it is about to enrol.
	if p.Detail == "" && s.e.r.enrolmentNote != "" {
		p.Detail = s.e.r.enrolmentNote
	}
	return p, nil
}

func (s *repositoryStage) Apply(ctx context.Context, env initflow.Env) (initflow.Outcome, error) {
	// A new machine's run is told before it is asked to type anything.
	if err := s.e.newMachineGuard(s.name); err != nil {
		return initflow.Outcome{}, err
	}
	if err := s.authorize(ctx, env); err != nil {
		return initflow.Outcome{}, err
	}
	r := s.e.r
	writes, retired := r.localWrites, r.rootsRetired
	r.repoEdits = nil
	if s.onboards != "" {
		r.repoEdits = map[string]string{s.onboards: "added"}
	}
	out, err := s.engineStage.Apply(ctx, env)
	if err != nil {
		return out, err
	}
	// The enrolment note and the apply's counts stay the Detail; neither says
	// that this run changed anything (D4892).
	moved := r.rootsRetired - retired
	out.Changed = s.onboards != "" || r.localWrites != writes || moved > 0
	out.Summary = ""
	if out.Changed {
		out.Summary = report.Short(repoStageSummary(r.repoEdits, moved))
	}
	return out, nil
}

// noteLocalWrite records a write of the local config and the repository entries
// it moved, from the joined documents before and after.
func (r *initRun) noteLocalWrite(old, data []byte) {
	r.localWrites++
	next, err := localcfg.ParseJoined(data)
	if err != nil {
		return
	}
	cur := &localcfg.Config{}
	if old != nil {
		if cur, err = localcfg.ParseJoined(old); err != nil {
			return
		}
	}
	note := func(repo, what string) {
		if r.repoEdits == nil {
			r.repoEdits = map[string]string{}
		}
		// An entry added in this stage stays "added" through later writes.
		if r.repoEdits[repo] != "added" || what == "removed" {
			r.repoEdits[repo] = what
		}
	}
	for repo, e := range next.Repos {
		if was, ok := cur.Repos[repo]; !ok {
			note(repo, "added")
		} else if !reflect.DeepEqual(was, e) {
			note(repo, "updated")
		}
	}
	for repo := range cur.Repos {
		if _, ok := next.Repos[repo]; !ok {
			note(repo, "removed")
		}
	}
}

// repoStageSummary names what the repository stage did: an entry added or
// removed first, then roots retired, then settings.
func repoStageSummary(edits map[string]string, moved int) string {
	of := func(what string) (repos []string) {
		for repo, w := range edits {
			if w == what {
				repos = append(repos, oneLineCLI(repo))
			}
		}
		return repos
	}
	for _, what := range []string{"added", "removed"} {
		switch repos := of(what); {
		case len(repos) == 1:
			return what + " " + repos[0]
		case len(repos) > 1:
			return fmt.Sprintf("%s %d repositories", what, len(repos))
		}
	}
	if moved > 0 {
		return fmt.Sprintf("%d %s moved to shared jobs", moved, plural(moved, "repository", "repositories"))
	}
	switch repos := of("updated"); {
	case len(repos) == 1:
		return "updated " + repos[0] + "'s settings"
	case len(repos) > 1:
		return fmt.Sprintf("updated %d repositories' settings", len(repos))
	}
	return "updated the local config"
}
