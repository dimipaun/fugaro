package runner

import (
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/verify"
)

// FindingKey is the key the triage stage writes for a finding of this file and
// summary (findingKey).
func FindingKey(file, summary string) string {
	return findingKey(Finding{File: file, Summary: summary})
}

// VerifiedAt says whether the runner's own test records in rec prove that sha
// passed. It is stricter than the run's readiness: it may stand in for CI, so
// an excused or a scoped run never counts.
func VerifiedAt(rec *runstore.Record, sha string) bool {
	if rec == nil || sha == "" {
		return false
	}
	at := *rec
	at.HeadSHA = sha
	last, _ := finalTest(&at)
	if last == nil || !last.CleanTree || !last.Passed {
		return false
	}
	// The run itself says its suite is still broken, or the pass ran nothing.
	if rec.Reason == ReasonUnreadFailures || rec.Reason == ReasonUnplacedFailures {
		return false
	}
	// Reason may name another cause, so only a whole pass clears an earlier run's failures.
	if _, whole, _ := lastTestVerify(rec.Verify); rec.FollowUp != nil && !whole {
		return false
	}
	if s := last.TestSelection; s != nil && s.Selected+s.PassedBefore == 0 {
		return false
	}
	// A selection leaves out what an earlier record of the commit ran.
	if last.TestSelection != nil {
		for _, v := range rec.Verify {
			if v.Runner && v.Kind == verify.KindTest && v.HeadSHA == sha && v.Excused {
				return false
			}
		}
	}
	// A `since` pass rests on the records it was measured from.
	own := make([]verify.Record, 0, len(rec.Verify))
	for _, v := range rec.Verify {
		if v.Runner {
			own = append(own, v)
		}
	}
	seen := map[string]bool{}
	for v := last; v != nil; v = newestLink(own, *v.BaseSHA, v.ScopeFilter) {
		if v.Excused || v.ScopeFilter != "" {
			return false
		}
		if v.Scope != verify.ScopeSince || v.BaseSHA == nil || seen[*v.BaseSHA] {
			break
		}
		seen[*v.BaseSHA] = true
	}
	return true
}
