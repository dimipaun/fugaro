package failure

import "github.com/dimipaun/fugaro/internal/verify"

// ClassForVerify is which class a verify record gives the commit it is about:
// the record that does not leave sha verified, or whose suite did not finish
// (verify.Record.Unfinished), is unverified_final_commit, one
// that ran the repository's tests and failed on it is tests_failed, and one
// its own clock stopped before the suite finished is verify_timeout. A record
// that does leave sha verified — a passing test on that commit, with a clean
// tree — has no refusal to name, and answers with no class at all.
//
// The timeout is asked before the failure, because a record carries both when
// it is one: a stopped suite fails for having no result, and the two say
// different things about the work — tests_failed is the work refusing, and
// verify_timeout is the setting having run out of time. A build or a lint
// record that timed out is not this: the repository's tests are what
// timeouts.verify bounds, and a record of another kind leaves the commit
// unverified either way.
//
// It is here rather than beside its caller because it is the class's own
// definition of the state, and because a definition does not read the record's
// words: the verdict is verify.Record's own fields (its kind, its commit, its
// tree and its exit), never the reason a run wrote about it, which is what
// design §5's reader needs the field for in the first place. The classes are
// this package's, so a site cannot spell one wrong and still compile.
func ClassForVerify(rec verify.Record, sha string) Class {
	if rec.Kind != verify.KindTest || rec.HeadSHA != sha || !rec.CleanTree {
		return UnverifiedFinalCommit
	}
	if rec.TimedOut {
		return VerifyTimeout
	}
	if !rec.Good() {
		// Nothing failed by name: the suite did not finish, so the work was
		// never refused.
		if rec.Unfinished {
			return UnverifiedFinalCommit
		}
		return TestsFailed
	}
	return ""
}
