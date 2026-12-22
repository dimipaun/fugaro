package projectpolicy

import (
	"context"
	"strings"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
)

// RepoProject is config's: that package's secret lists take it, and this one
// imports it.
type RepoProject = config.RepoProject

// ProjectResolver answers which project a canonical Bitbucket repository is in.
// A repository it cannot see is the zero RepoProject and no error; an error is
// the lookup failing, and admits nothing.
type ProjectResolver interface {
	RepoProject(ctx context.Context, canonical string) (RepoProject, error)
}

// ProjectPattern splits "bitbucket/<ws>/<key>/<repo>". The workspace and key
// are literal; repo may carry "*". Only Bitbucket reads a third segment as a
// project, since it alone never nests repositories (D4741).
func ProjectPattern(p string) (ws, key, repo string, ok bool) {
	s := strings.Split(p, "/")
	if len(s) != 4 || s[0] != gitprov.KindBitbucket || s[1] == "" || s[2] == "" || s[3] == "" ||
		strings.Contains(s[1], "*") || strings.Contains(s[2], "*") {
		return "", "", "", false
	}
	return s[1], s[2], s[3], true
}

// AdmitsIn is Admits with project patterns decided by r.
func (p *Policy) AdmitsIn(ctx context.Context, r ProjectResolver, profile, canonical string) (bool, error) {
	if _, err := p.ProfileFor(profile); err != nil {
		return false, err
	}
	return AdmitRepoIn(ctx, r, p.AllowRepos, p.BitbucketProjectPins, canonical)
}

// AdmissionRefusalIn is AdmissionRefusal with project patterns decided by r. A
// resolver's error is returned, never worded as a refusal.
func (p *Policy) AdmissionRefusalIn(ctx context.Context, r ProjectResolver, profile, canonical string) (string, error) {
	ok, err := p.AdmitsIn(ctx, r, profile, canonical)
	if err != nil || ok {
		return "", err
	}
	return NotAdmitted(p.AllowRepos, canonical), nil
}
