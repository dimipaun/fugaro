package cli

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
	"github.com/dimipaun/fugaro/internal/gitproxy"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/repourl"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/task"
)

// contextRefRemote is where a context repository's refs are read; tests point
// it at a local remote.
var contextRefRemote = func(kind, repo string) (string, error) {
	return repourl.CloneURL(kind, repo, "")
}

// contextKind is the provider a run's context repositories are on: its own.
func contextKind(slug, repo string) string {
	if k, ok := runner.ProviderForSlug(slug, repo); ok {
		return k
	}
	return gitprov.KindGitHub
}

var pinnedCommitRE = regexp.MustCompile(`^[0-9a-f]{40}$`)

// contextRead is how the launcher reads a private repository's refs: through
// the credentials service, as the person who launches.
type contextRead struct {
	ServiceURL string
	Identity   func(context.Context) (string, error)
}

func contextReadOf(lc *localcfg.Config) contextRead {
	url := configuredCredentialsServiceURL(lc)
	id, _ := personMintTokens(func(ctx context.Context) (personMint, error) {
		return serviceReadIdentity(ctx, url, "reading a --context ref")
	})
	return contextRead{ServiceURL: url, Identity: id}
}

// contextRefResolve is the resolver pinContextRefs calls; tests replace it.
var contextRefResolve = resolveContextRef

const contextRefTimeout = 30 * time.Second

// contextBareNames is a task's context entries as repository names: the claim,
// the policy admission and every reader of "which repositories" take these, a
// ref never goes into them.
func contextBareNames(entries []string) []string {
	if len(entries) == 0 {
		return nil
	}
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i], _ = task.SplitContextEntry(e)
	}
	return out
}

// contextRefProblem is why ref cannot name a branch or tag, or "".
func contextRefProblem(ctx context.Context, ref string) string {
	switch {
	case ref == "":
		return "names no branch or tag after @"
	case gitops.IsFullSHA(ref):
		return "names a commit; name a branch or tag, the launch pins the commit itself"
	case strings.HasPrefix(ref, "-") || strings.ContainsAny(ref, "*?[\\"):
		return "is not a branch or tag name"
	}
	cctx, cancel := context.WithTimeout(ctx, contextRefTimeout)
	defer cancel()
	if gitCmd(cctx, os.TempDir(), "check-ref-format", "refs/heads/"+ref).Run() != nil {
		return "is not a branch or tag name"
	}
	return ""
}

// resolveContextRef is the commit of ref on repo: the exact branch, else the
// tag (peeled when annotated); a name that is both or neither is refused.
func resolveContextRef(ctx context.Context, kind, repo, ref string, rd contextRead) (string, error) {
	if kind == gitprov.KindBitbucket {
		return resolveBitbucketContextRef(ctx, repo, ref, rd)
	}
	url, err := contextRefRemote(kind, repo)
	if err != nil {
		return "", err
	}
	cctx, cancel := context.WithTimeout(ctx, contextRefTimeout)
	defer cancel()
	head, tag := "refs/heads/"+ref, "refs/tags/"+ref
	cmd := exec.CommandContext(cctx, "git", append(append([]string{}, gitHardening...), "ls-remote", "--quiet", "--", url, head, tag, tag+"^{}")...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0", "GIT_SSH_COMMAND=ssh -o BatchMode=yes")
	cmd.Dir = os.TempDir()
	cmd.WaitDelay = 5 * time.Second
	out, err := cmd.Output()
	if err != nil {
		return "", fmt.Errorf("could not read the refs of %s: %v", repo, err)
	}
	var branch, light, peeled string
	for _, line := range strings.Split(string(out), "\n") {
		sha, name, ok := strings.Cut(strings.TrimSpace(line), "\t")
		if !ok || !gitops.IsFullSHA(sha) {
			continue
		}
		switch name {
		case head:
			branch = sha
		case tag:
			light = sha
		case tag + "^{}":
			peeled = sha
		}
	}
	if peeled != "" {
		light = peeled
	}
	switch {
	case branch != "" && light != "":
		return "", fmt.Errorf("%s has both a branch and a tag named %s; delete one or pin the other by name", repo, ref)
	case branch != "":
		return branch, nil
	case light != "":
		return light, nil
	}
	return "", fmt.Errorf("%s has no branch or tag named %s", repo, ref)
}

// resolveBitbucketContextRef reads the ref list through the person proxy: the
// launcher holds no Bitbucket credential, so an anonymous ls-remote cannot see
// a private repository.
func resolveBitbucketContextRef(ctx context.Context, repo, ref string, rd contextRead) (string, error) {
	if rd.ServiceURL == "" {
		return "", errNoServiceFor(repo)
	}
	owner, name, ok := gitprov.SplitRepo(repo)
	if !ok {
		return "", fmt.Errorf("repository %q must look like owner/name", repo)
	}
	p, err := openBitbucketRead(rd.ServiceURL, owner, name, rd.Identity)
	if err != nil {
		return "", err
	}
	r, ok := p.(interface {
		ResolveRef(context.Context, string) (string, error)
	})
	if !ok {
		return "", fmt.Errorf("the provider of %s cannot resolve a ref", repo)
	}
	cctx, cancel := context.WithTimeout(ctx, contextRefTimeout)
	defer cancel()
	sha, err := r.ResolveRef(cctx, ref)
	var se *httpjson.StatusError
	if !errors.As(err, &se) {
		return sha, err
	}
	switch {
	// ResolveRef's own miss; an upstream 404 (repository gone or hidden) says nothing of the ref.
	case se.Status == http.StatusNotFound && strings.HasPrefix(se.Body, "no branch or tag named "):
		return "", fmt.Errorf("%s has no branch or tag named %s", repo, ref)
	case se.Status == http.StatusBadRequest && strings.Contains(se.Body, gitproxy.ReasonNotAdmitted):
		return "", fmt.Errorf("%s is not admitted: run `%s project repos add %s --allow-list-only`", repo, selfCommand(), repo)
	}
	// The body is the service's or Bitbucket's text, never echoed.
	return "", fmt.Errorf("could not read the refs of %s through the credentials service (HTTP %d)", repo, se.Status)
}

// pinContextRefs turns the flag's owner/name@ref entries into owner/name@<sha>;
// a bare entry stays bare.
func pinContextRefs(ctx context.Context, kind string, entries []string, rd contextRead, info func(string)) ([]string, error) {
	out := make([]string, len(entries))
	for i, e := range entries {
		repo, ref := task.SplitContextEntry(e)
		if ref == "" || pinnedCommitRE.MatchString(ref) {
			// A commit here is a pin an earlier pass of this launch wrote back.
			out[i] = e
			continue
		}
		sha, err := contextRefResolve(ctx, kind, repo, ref, rd)
		if err != nil {
			return nil, userErr("--context %s: %v", e, err)
		}
		if p := task.ContextEntryProblem(repo + "@" + sha); p != "" {
			return nil, userErr("--context %q: the commit %q resolved for it %s", e, sha, p)
		}
		info(fmt.Sprintf("--context %s: %q -> %s", repo, ref, sha))
		out[i] = repo + "@" + sha
	}
	return out, nil
}
