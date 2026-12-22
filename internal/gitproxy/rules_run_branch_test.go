package gitproxy

import "testing"

func TestGitproxyRunBranchPinsASluggedIdentityExactly(t *testing.T) {
	const slugged = "fugaro/20260101-000000-ab12--fix-login"
	id := Identity{Run: "20260101-000000-ab12", Branch: slugged}
	push := func(ref string) Verdict {
		return decidePush(Request{UpdatesRead: true, Updates: []RefUpdate{{Ref: ref, New: "1"}}}, id)
	}
	if got := push("refs/heads/" + slugged); !got.Allow {
		t.Errorf("a push to the identity's slugged branch = %+v, want it allowed", got)
	}
	for _, ref := range []string{"refs/heads/fugaro/20260101-000000-ab12", "refs/heads/fugaro/20260101-000000-ffff--fix-login"} {
		if got := push(ref); got.Allow || got.Reason != ReasonOtherRef {
			t.Errorf("a push to %s = %+v, want %q", ref, got, ReasonOtherRef)
		}
	}
}
