package cli

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"slices"
	"strings"
	"sync"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// personProjects is the person route's client for lc's credentials service, a
// seam so a test stands a service in for it.
var personProjects = func(lc *localcfg.Config) (creds.PersonProjectsClient, error) {
	url := configuredCredentialsServiceURL(lc)
	if url == "" {
		return nil, fmt.Errorf("this project has no credentials service: run `%s update`", selfCommand())
	}
	identity, _ := personMintTokens(func(ctx context.Context) (personMint, error) {
		return serviceReadIdentity(ctx, url, "reading a repository's Bitbucket project")
	})
	return &creds.ServicePersonProjects{URL: url, HTTP: doctorClient(), IDToken: identity}, nil
}

// bbLookupError is a failed project lookup: never "in no project".
type bbLookupError struct {
	repo string
	err  error
}

func (e *bbLookupError) Error() string {
	return fmt.Sprintf("the Bitbucket project of %s could not be looked up: %s", safetext.Field(e.repo), oneLineCLI(e.err.Error()))
}

func (e *bbLookupError) Unwrap() error { return e.err }

// bbProjects is one command's projectpolicy.ProjectResolver: the first miss
// asks for every wanted repository at once, and a failure is not retried.
type bbProjects struct {
	lc *localcfg.Config

	mu     sync.Mutex
	want   map[string]bool
	got    map[string]projectpolicy.RepoProject
	failed map[string]error
}

func newBBProjects(lc *localcfg.Config) *bbProjects {
	return &bbProjects{lc: lc, want: map[string]bool{}, got: map[string]projectpolicy.RepoProject{}, failed: map[string]error{}}
}

// Want adds to the next ask those of repos (canonical) whose workspace a
// project pattern in patterns names.
func (b *bbProjects) Want(patterns []string, repos ...string) {
	named := map[string]bool{}
	for _, p := range patterns {
		if ws, _, _, ok := projectpolicy.ProjectPattern(p); ok {
			named[ws] = true
		}
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, r := range repos {
		if s := strings.Split(r, "/"); len(s) == 3 && s[0] == "bitbucket" && named[s[1]] {
			b.want[r] = true
		}
	}
}

// RepoProject implements projectpolicy.ProjectResolver.
func (b *bbProjects) RepoProject(ctx context.Context, canonical string) (projectpolicy.RepoProject, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if p, ok := b.got[canonical]; ok {
		return p, nil
	}
	if err, ok := b.failed[canonical]; ok {
		return projectpolicy.RepoProject{}, err
	}
	b.want[canonical] = true
	var ask []string
	for _, r := range slices.Sorted(maps.Keys(b.want)) {
		if _, ok := b.got[r]; !ok && b.failed[r] == nil {
			ask = append(ask, r)
		}
	}
	var ans creds.PersonProjectsAnswer
	client, err := personProjects(b.lc)
	if err == nil {
		ans, err = client.PersonProjects(ctx, creds.PersonProjectsRequest{Repositories: ask})
	}
	if err == nil {
		for _, r := range ans.Repositories {
			b.got[r.Repository] = projectpolicy.RepoProject{Key: r.Key, UUID: r.UUID}
		}
		err = errors.New("the service did not answer for it")
	}
	for _, r := range ask {
		if _, ok := b.got[r]; !ok {
			b.failed[r] = &bbLookupError{repo: r, err: err}
		}
	}
	if p, ok := b.got[canonical]; ok {
		return p, nil
	}
	return projectpolicy.RepoProject{}, b.failed[canonical]
}

// failure is one of the lookups that failed, or nil.
func (b *bbProjects) failure() error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	for _, r := range slices.Sorted(maps.Keys(b.failed)) {
		return b.failed[r]
	}
	return nil
}

// admittingEntry is the entry of allow that admits canonical, one that matches
// by name before a project one; "" is none.
func admittingEntry(ctx context.Context, r projectpolicy.ProjectResolver, allow []string, pins map[string]string, canonical string) (string, error) {
	for _, e := range allow {
		if projectpolicy.MatchRepo(e, canonical) {
			return e, nil
		}
	}
	for _, e := range allow {
		ok, err := projectpolicy.AdmitRepoIn(ctx, r, []string{e}, pins, canonical)
		if err != nil {
			return "", err
		}
		if ok {
			return e, nil
		}
	}
	return "", nil
}

// bbProjectsOf is this command's one resolver.
func (e *cloudEnv) bbProjectsOf() *bbProjects {
	e.projectsOnce.Do(func() { e.projects = newBBProjects(e.lc) })
	return e.projects
}

// noteProjects says once that a launch check was left to the service.
func (e *cloudEnv) noteProjects(err error) {
	e.projectsNoted.Do(func() {
		w := e.launchWarn
		if w == nil {
			w = io.Writer(os.Stderr)
		}
		fmt.Fprintf(w, "note: %v; the service decides\n", err)
	})
}
