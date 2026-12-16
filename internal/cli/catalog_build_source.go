package cli

import (
	"fmt"

	"github.com/dimipaun/fugaro/internal/pluginwire"
)

const (
	catalogWhyBranchHead   = "branch head"
	catalogWhyCheckoutHead = "checkout HEAD"
	catalogWhyLastBuild    = "last build's commit"
)

// catalogBuildSource is what one catalog build clones and why that commit.
type catalogBuildSource struct {
	Entry, Repo, Branch, Commit, Why string
}

func (s catalogBuildSource) Line() string {
	repo := pluginwire.Printable(s.Repo)
	if s.Branch != "" {
		repo += "@" + pluginwire.Printable(s.Branch)
	}
	return fmt.Sprintf("%s: building %s at %s (%s)", s.Entry, repo, shortSha(s.Commit), s.Why)
}

func shortSha(c string) string {
	if len(c) > 7 {
		return c[:7]
	}
	return c
}
