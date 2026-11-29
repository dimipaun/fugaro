package cli

import (
	"context"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

// anchorHintText points at the command that writes the gcp_project line where
// a checkout lacks it (doctor's gcp-project-line check, image refresh's own
// note): fugaro project repos add, whose one argument is that checkout's own
// repository, run there, which prints the line and checks the images before it
// offers the edit (R14).
func anchorHintText(repo string) string {
	return "to let teammates skip setup, run fugaro project repos add " + repo + " in this checkout (it checks the images first)"
}

// needsAnchorHint names the repository of co, a checkout of one lc lists, when
// it has no gcp_project: line although lc's installation could take one (a
// convention-named runs bucket): the argument fugaro project repos add needs.
// A repository not onboarded yet is not pointed at the anchor command, which
// would refuse it.
func needsAnchorHint(ctx context.Context, co *localcfg.Checkout, lc *localcfg.Config) (string, bool) {
	if co == nil || lc == nil || lc.GCPProject == "" || co.GCPProject != "" || co.Project != lc.Name || customBucketNote(lc) != "" {
		return "", false
	}
	oi, ok := readOrigin(ctx, co.Root)
	if !ok || !repoKnown(lc, oi) {
		return "", false
	}
	return oi.Repo, true
}
