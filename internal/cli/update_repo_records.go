package cli

import (
	"context"
	"fmt"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// convergeSharedEnrolments is the checkout door's own enrolment of a repository
// a shared profile admits (the admission repoEngine takes for every
// repository), run once per such
// repository of the project's whole list: the switch a launch reads and R12's
// two facts (recordCredentialsServiceReady), then the entry and the project
// sync (enrolSharedRepo over writeRepoConfig). It is what a `--repo` run did
// in each repository's own checkout — the second command the update HARD
// RULE forbids — composed from the default branch the walk already read, with
// no checkout of any repository on this machine.
//
// Without it a plain update left three things to that command, and this is the
// whole of why the owner ran it in three checkouts after a clean project-wide
// update: R12's two facts (provider_keys_served, stage_account_served) stayed
// unjudged on every entry, because the record is the door's and nothing outside
// a checkout called it — recordCredentialsServiceReady's own comment names the
// reason it was never reached ("a run outside a checkout, whose repository
// stage is skipped, leaves every entry as it was") and UO2 made that stage walk
// instead, so the walk has to make this call; the entry's own fields were never
// written from the repository's default branch; and the shared config was never
// published after either.
//
// Its one caller is UO2's walk, whose own admission decides the list, so the
// two read one rule (infra.SharedRepo) and a
// repository the walk retires is enrolled here first, as the door's order for
// one is (repoEngine: enrolSharedRepo, then retireSharedRoot) — a repository
// whose retirement a hold leaves for a later update is still enrolled by this
// one.
//
// It is the door's own order per repository and the door's own functions: the
// record BEFORE the spec, because the spec is built from the entry the record
// writes, and the entry, the workflow secrets and the shared config through
// enrolSharedRepo, whose write is per repository as the door's is, each one
// carrying the one before it (the diff base is re-read from the file).
//
// R12's record is written for the repositories a shared profile admits and
// never for the others: the record says "this repository's root has been
// applied with the credentials service on", and only an apply makes the
// roles/run.invoker grant it claims (recordCredentialsServiceReady's own
// comment). A repository that keeps its per-repository root is a repository
// whose root this run does not apply, and the walk prints its own line for it.
//
// A repository whose spec cannot be composed from its default branch, or whose
// enrolment write fails, is named in one line and left as it was (R13): the
// retirement below does not reach it either, and a later update tries again.
func (r *initRun) convergeSharedEnrolments(ctx context.Context, lc *localcfg.Config, policy *projectpolicy.Policy, outs infra.InstallationOutputs, served []servedRepo) {
	path := r.res.Config
	if path == "" || lc == nil || len(served) == 0 {
		return
	}
	old, err := localcfg.ReadConfigFile(path)
	if err != nil {
		// The Installation stage's own write already reported a file this run
		// could not read; this pass is not the run's local-config write.
		return
	}
	for _, s := range served {
		repo, cfg := s.view.Repo, s.view.Cfg
		// Whether this repository is served by a shared job at all, asked
		// before anything is recorded for it: the walk's admission is the
		// whole rule (SharedRepo), so this pass enrols only a repository the
		// update really puts on the project's shared jobs.
		shared, err := infra.SharedRepoIn(ctx, r.bbProjects(lc), policy, cfg.Git.Provider, repo)
		if err != nil {
			r.warn(fmt.Sprintf("note: %s was not enrolled here: %v", oneLineCLI(repo), err))
			continue
		}
		if !shared {
			continue
		}
		// cfg.Git.Provider is the door's own value here (repoEngine resolves
		// the checkout's file first), and infra.Repo refuses a local config
		// that records another one. The auth the record is judged on is the
		// default branch's own — it refuses the retired key, so the auth is
		// always the vertex arm the reader collapsed to (R1).
		r.recordCredentialsServiceReady(ctx, lc, outs, cfg, policy, repo, cfg.Git.Provider, "vertex", infra.WorkflowAccounts(cfg, lc, repo), policyBudgetMode(policy))
		// The spec is built a second time after the record, on purpose: the
		// record is what says whether this repository's jobs mount the
		// provider keys or take them from the service, and the spec reads that
		// out of the entry (repoEngine's own order, init.go).
		sets := config.SetsGitBaseBranch(s.view.YAML)
		spec, err := infra.Repo(infra.Inputs{LC: lc, Repo: repo, Cfg: cfg, FileSetsBaseBranch: &sets, Policy: policy, Projects: r.bbProjects(lc), Installation: outs, GitHubAppID: r.o.githubAppID})
		if err != nil {
			r.warnRepo(repo, fmt.Sprintf("note: %s was not enrolled here: its spec could not be composed from its default branch (%v)", oneLineCLI(repo), oneLineCLI(err.Error())))
			continue
		}
		if err := r.enrolSharedRepo(ctx, lc, spec, cfg, path, old); err != nil {
			r.warnRepo(repo, fmt.Sprintf("note: %s was not enrolled here: %v; fix that and run `fugaro update` again", oneLineCLI(repo), oneLineCLI(err.Error())))
			continue
		}
		if b, err := localcfg.ReadConfigFile(path); err == nil {
			old = b
			// The next repository's write builds on the FILE, not on the
			// config this pass started from: writeRepoConfig clones lc.Repos,
			// so an lc left as it was would write every entry this pass has
			// already rewritten back as it found it — undoing the records it
			// cleared (the stale vertex record among them) and making the line
			// it printed for them a lie, one repository per pass. The file is
			// this pass's own last write, so its bytes are the state the next
			// write must carry forward. A file it cannot parse keeps the
			// config; the write below reports that failure itself.
			lc = r.reloadWritten(b, lc)
		}
	}
}
