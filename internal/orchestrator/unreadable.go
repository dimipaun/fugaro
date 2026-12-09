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
// configuration could not be read: the repository, the cause in a few words a
// log line carries, and the read's own refusal where a caller has one (never a
// token in any of them).
//
// It is the value the launcher hands back wrapped around ErrRepoUnavailable,
// and the value the cycle records on its report (Report.UnreadableRepos) and
// prints one line of. Why is what that line carries: a few words, because the
// read's whole refusal names a ref, a checkout and a way out and would not fit
// one. Refusal is the same failure in the words a person reads where the
// launch is made by hand — the daemon's launcher is the one that both skips a
// repository and reports it, and the text a caller prints is the refusal it
// would have printed before there was a skip.
type RepoUnavailable struct {
	// Repo is the repository the launch was for, as the item names it
	// ("owner/name").
	Repo string
	// Why is the cause in a few words: what about this repository's read
	// failed, short enough for the one line the daemon logs.
	Why string
	// Refusal is the read's own refusal, where the value came from one: the
	// whole message, which names the repository, the ref and the way out.
	// It is what Error answers with, so a caller that prints the failure
	// prints the refusal rather than the skip's summary of it.
	Refusal error
}

func (e *RepoUnavailable) Error() string {
	if e.Refusal != nil {
		return e.Refusal.Error()
	}
	return fmt.Sprintf("this repository's fugaro.yaml could not be read: %s (%s)", e.Repo, e.Why)
}

// Is makes errors.Is(err, ErrRepoUnavailable) true for every value of this
// type, so a caller reads the skip with the sentinel and never by type alone.
func (e *RepoUnavailable) Is(target error) bool { return target == ErrRepoUnavailable }

// Unwrap keeps what the refusal was built on reachable — the read's own
// failure, and through it the class of exit a caller reads — and the sentinel
// itself where there is no refusal (a value a test or a report made up).
func (e *RepoUnavailable) Unwrap() error {
	if e.Refusal != nil {
		return e.Refusal
	}
	return ErrRepoUnavailable
}
