package gitprov

// A commit's checks, read the way the escalation ladder's gate reads them
// (E8, D1245). Nothing here reads a branch protection rule: the gate's
// question is what the checks reported at the commit said, and a commit whose
// checks cannot be read is never green.

// CIState is the state of one commit's checks, as a Checks read reports it.
//
// The zero value is CIUnknown, which is what the ladder's gate must see when
// anything is missing: a read that failed, a caller that ignored an error, and
// a commit with no checks at all all fail closed.
type CIState int

const (
	// CIUnknown is a commit whose checks do not say it passed: no check was
	// reported at all, a reported one has not finished, or the read failed.
	// It is never green.
	CIUnknown CIState = iota
	// CIGreen is at least one reported check, every one of them concluded
	// success.
	CIGreen
	// CIRed is at least one reported check that concluded something other
	// than success.
	CIRed
)

// String names the state for a message; a value outside the three is unknown,
// which is the direction this type fails in.
func (s CIState) String() string {
	switch s {
	case CIGreen:
		return "green"
	case CIRed:
		return "red"
	default:
		return "unknown"
	}
}

// CheckRun is one check reported at a commit: whether it has finished, and
// what it concluded when it did. The spellings are GitHub's own — status
// "queued", "in_progress" or "completed", and, once completed, a conclusion
// such as "success", "failure", "neutral", "cancelled", "skipped" or
// "timed_out" — and an adapter that reads another host's reports maps them
// onto these two words rather than passing its own through, so ChecksState has
// one reading and not one per host.
type CheckRun struct {
	Status     string
	Conclusion string
	// Name and Output are the check's own words, which are untrusted. Output is
	// what the host lists beside the result, "" where it lists nothing.
	Name   string
	Output string
	// Job is the GitHub Actions job that the check is, whose log can be read, and
	// 0 for any other check.
	Job int64
}

// The words ChecksState and ChecksPassed read: a check that has finished, the
// one conclusion that counts as passing, and the two ChecksPassed lets by.
const (
	checkCompleted = "completed"
	checkSuccess   = "success"
	checkSkipped   = "skipped"
	checkNeutral   = "neutral"
)

// The four statuses a check carries while it has not concluded, which are the
// ones ChecksPending reads as movement: GitHub's own words for a run that has
// been requested, queued or started, and for the combined status of a commit
// whose checks are still to come. A status outside them this code does not
// place, and does not read as movement.
const (
	checkQueued     = "queued"
	checkInProgress = "in_progress"
	checkPending    = "pending"
	checkRequested  = "requested"
)

// ChecksState is the state of a commit's checks: CIGreen only when at least
// one check is reported and every reported one concluded success.
//
// A commit with no checks, a check that has not finished, and a finished check
// whose conclusion this code cannot read are CIUnknown rather than green.
// That last one is the case F25 is about: a repository that runs no CI on
// pull requests reports no checks at all, and reading "nothing ran here" as
// green would merge on nothing. A check that concluded anything else —
// failure, cancelled, timed_out, neutral, skipped — is CIRed: the commit was
// judged, and it did not pass.
func ChecksState(runs []CheckRun) CIState {
	if len(runs) == 0 {
		return CIUnknown
	}
	state := CIGreen
	for _, r := range runs {
		switch {
		case r.Status != checkCompleted:
			// Still queued or running: the commit's checks have no answer
			// yet, whatever the ones that have finished said.
			return CIUnknown
		case r.Conclusion == "":
			// Finished with nothing this code can read.
			return CIUnknown
		case r.Conclusion != checkSuccess:
			state = CIRed
		}
	}
	return state
}

// ChecksPassed reports whether a commit's checks allow a merge the way GitHub's
// required checks do: skipped and neutral ones do not block, but at least one
// check must have succeeded and none may be unfinished or unreadable (D5469).
func ChecksPassed(runs []CheckRun) bool {
	passed := false
	for _, r := range runs {
		if r.Status != checkCompleted {
			return false
		}
		switch r.Conclusion {
		case checkSuccess:
			passed = true
		case checkSkipped, checkNeutral:
		default:
			return false
		}
	}
	return passed
}

// ChecksPending reports whether a commit's checks are still moving: a check that
// is requested, queued, pending or running has no answer yet, and what the
// commit's checks say may be different next cycle.
//
// It is the reading beside ChecksState and not a fourth state, because CIUnknown
// covers three things a caller acting on it has to tell apart. A commit whose
// checks have not concluded is one to wait for; a commit with no checks reported
// at all, and one whose finished check concluded something this code cannot
// read, are answers — nobody is going to report anything more, and a caller that
// waits for them waits for ever. Only the first is this.
//
// The four are the whole of it, and a status outside them is not movement: a
// reading this code cannot place may be anything, and calling it movement is the
// direction that fails worst — GitHub's "waiting" is a deployment approval
// nobody has answered, which no cycle changes until a person does, so a caller
// that waited on it would wait for ever and tell nobody. It is answering false
// there, and the caller asks a person, which is what that check is waiting for.
// The other side of the line is the status this reading cannot tell from real
// work — a commit status a dead job left at "pending" — and a caller that waits
// on movement bounds that wait rather than trusting it (the ladder's
// mergeRetryWindow).
func ChecksPending(runs []CheckRun) bool {
	for _, r := range runs {
		switch r.Status {
		case checkQueued, checkInProgress, checkPending, checkRequested:
			return true
		}
	}
	return false
}
