package gitprov

import "fmt"

// What landing needs from the host (F15, F24). Every zero value below is "not
// read", so a caller that drops an error still has nothing it can land on.

// LandChecks is the one answer a head's checks give.
type LandChecks string

const (
	LandChecksPass LandChecks = "pass"
	LandChecksFail LandChecks = "fail"
	// LandChecksPending is also a check whose answer cannot be placed, and a
	// commit whose every check was skipped: neither says the commit passed.
	LandChecksPending LandChecks = "pending"
	LandChecksNone    LandChecks = "none"
)

// LandConflict is whether the host can merge the head into the base.
type LandConflict string

const (
	LandConflictNone      LandConflict = "none"
	LandConflictFound     LandConflict = "conflict"
	LandConflictComputing LandConflict = "computing" // the host has no answer yet; ask again
)

// LandReviews is whether the reviews the host requires are there.
type LandReviews string

const (
	LandReviewsNoneMissing      LandReviews = "none_missing"
	LandReviewsMissing          LandReviews = "missing"
	LandReviewsChangesRequested LandReviews = "changes_requested"
	// LandReviewsNotReported is a host that does not say which reviews it
	// requires, to this credential. It is not "none missing".
	LandReviewsNotReported LandReviews = "not_reported"
)

// LandBaseCommits is how many of the base's latest commits are searched for a
// check before the base is said to have none.
const LandBaseCommits = 10

// LandRead is a pull request as its host sees it, at one head.
type LandRead struct {
	// PR holds the base and head branches, the author and the head. It and the
	// two fields after it are filled in beside an error too, when they were read.
	PR PRInfo
	// Fork is a head repository that is another one, or that the host no longer names.
	Fork bool
	// AuthorUUID is Bitbucket's second name for the author, the one Fugaro's own
	// token identities are kept under; "" on GitHub.
	AuthorUUID string
	// BaseSHA is the base branch's tip that Paths was read against.
	BaseSHA string
	// Paths are the changed paths from BaseSHA to the head, a rename's old one too.
	Paths []string
	// PathsComplete is false when the host may have left paths out. A merge
	// commit between the base and the head counts as that: with several merge
	// bases the host compares with one, and a path that undoes another is missing.
	PathsComplete bool
	Conflict      LandConflict
	Reviews       LandReviews
	Checks        LandChecks
	// ChecksMoving is set only with LandChecksPending: a check is still queued
	// or running. Without it the answer will not change by itself.
	ChecksMoving bool
	// Failed are the checks that make Checks LandChecksFail.
	Failed []CheckRun
	// BaseWithoutChecks is set only with LandChecksNone: none of the base's
	// latest LandBaseCommits commits has a check either.
	BaseWithoutChecks bool
}

// Touches reports whether the changed paths hold one that named picks. A list
// that is not complete counts as holding one.
func (r LandRead) Touches(named func(paths []string) bool) bool {
	return !r.PathsComplete || named(r.Paths)
}

// CheckLandHead refuses a pull request that LandRead cannot answer for at sha:
// ErrPRNotOpen, then ErrHeadMoved. sha must be a full commit, because an author
// can make two commits that share an abbreviation.
func CheckLandHead(info PRInfo, sha string) error {
	if info.State != PROpen {
		return fmt.Errorf("pull request #%d is %s: %w", info.Number, info.State, ErrPRNotOpen)
	}
	if len(sha) != 40 && len(sha) != 64 {
		return fmt.Errorf("pull request #%d: %q is not a full commit", info.Number, sha)
	}
	if err := CheckExpectedHead(info.HeadSHA, sha); err != nil {
		return fmt.Errorf("pull request #%d: %w", info.Number, err)
	}
	if info.Base == "" || info.SourceBranch == "" {
		return fmt.Errorf("pull request #%d: the host names no base or head branch", info.Number)
	}
	return nil
}

// LandChecksOf is the answer runs give. A failure wins over a check still
// running: nothing that finishes later can make the commit pass.
func LandChecksOf(runs []CheckRun) LandChecks {
	if len(runs) == 0 {
		return LandChecksNone
	}
	if len(FailedChecks(runs)) > 0 {
		return LandChecksFail
	}
	if ChecksPassed(runs) {
		return LandChecksPass
	}
	return LandChecksPending
}

// FailedChecks are the finished checks of runs that failed.
func FailedChecks(runs []CheckRun) []CheckRun {
	var out []CheckRun
	for _, r := range runs {
		if r.Status != checkCompleted {
			continue
		}
		switch r.Conclusion {
		case checkSuccess, checkSkipped, checkNeutral, "":
		case "action_required", "stale":
			// It waits for a person, or never ended: nothing failed.
		default:
			out = append(out, r)
		}
	}
	return out
}
