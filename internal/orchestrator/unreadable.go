package orchestrator

import "fmt"

// ErrRepoUnavailable is the sentinel a launcher returns for a repository whose
// own configuration could not be read: the one failure a cycle skips rather
// than fails on. It is not "the launch failed" — a launcher that cannot start a
// run for any other reason still fails the cycle, because that is the
// daemon's own fault and a person has to see it — and it is not the whole
// project's: an installation's identity that cannot be minted, or the state
// node that cannot be read, is a fact about the daemon and fails the cycle as
// it always did (a person cannot fix one repository by reading the log).
//
// It is a repository's own read at the forge (project_job.go's
// serviceReadRefusal): its fugaro.yaml at the ref the run checks out could not
// be read, so the job this repository's items would run on cannot be decided.
// One such repository is that repository's items' turn and nothing else: the
// items beside it, in this repository and in every other the node names, are
// other work, and a cycle that stopped on one unreadable repository is the
// daemon a person has to restart by hand (the trip of 2026-12-08).
var ErrRepoUnavailable = fmt.Errorf("orchestrator: this repository's configuration could not be read")

// RepoUnavailable is one repository a cycle skipped because its own
// configuration could not be read: the repository, and the cause in a few
// words a log line carries (never a token and never the read's whole
// refusal, which names a checkout and runs long).
//
// It is the value the launcher hands back wrapped around ErrRepoUnavailable,
// and the value the cycle records on its report (Report.UnreadableRepos) and
// prints one line of. Everything it holds is a repository name and a short
// cause; nothing of the read's credential reaches it.
type RepoUnavailable struct {
	// Repo is the repository the launch was for, as the item names it
	// ("owner/name").
	Repo string
	// Why is the cause in a few words: what about this repository's read
	// failed, short enough for the one line the daemon logs.
	Why string
}

func (e *RepoUnavailable) Error() string {
	return fmt.Sprintf("this repository's fugaro.yaml could not be read: %s (%s)", e.Repo, e.Why)
}

// Is makes errors.Is(err, ErrRepoUnavailable) true for every value of this
// type, so a caller reads the skip with the sentinel and never by type alone.
func (e *RepoUnavailable) Is(target error) bool { return target == ErrRepoUnavailable }

// Unwrap keeps the sentinel reachable through errors.As/Is chains as well.
func (e *RepoUnavailable) Unwrap() error { return ErrRepoUnavailable }
