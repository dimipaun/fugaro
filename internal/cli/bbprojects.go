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

// personProjectsBatch is the most names the service takes in one request.
const personProjectsBatch = 256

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
	// listing is update's: one workspace listing answers most repositories, so
	// the route's hourly reads are left for the rest (D4750).
	listing bool
	listed  map[string]bool // workspace to "the listing answered"
}

func newBBProjects(lc *localcfg.Config) *bbProjects {
	return &bbProjects{lc: lc, want: map[string]bool{}, got: map[string]projectpolicy.RepoProject{}, failed: map[string]error{}, listed: map[string]bool{}}
}

// Want adds to the next ask those of repos (canonical) whose workspace a
// project pattern in patterns names. A name that is not canonical, or that a
// plain pattern already admits, is skipped: the reads are budgeted.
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
		if s := strings.Split(r, "/"); len(s) == 3 && s[0] == "bitbucket" && named[s[1]] && isCanonical(r) && !projectpolicy.AdmitRepo(patterns, r) {
			b.want[r] = true
		}
	}
}

// seed records an answer the command already holds, so it is not asked for.
func (b *bbProjects) seed(canonical string, p projectpolicy.RepoProject) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.got[canonical] = p
}

// isCanonical reports whether projectpolicy.Canonical returns repo unchanged.
// Any other name is never asked for: the service refuses its whole batch.
func isCanonical(repo string) bool {
	provider, name, _ := strings.Cut(repo, "/")
	c, err := projectpolicy.Canonical(provider, name)
	return err == nil && c == repo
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
	unanswered := func() (ask []string) {
		for _, r := range slices.Sorted(maps.Keys(b.want)) {
			if _, ok := b.got[r]; !ok && b.failed[r] == nil {
				ask = append(ask, r)
			}
		}
		return ask
	}
	ask := unanswered()
	if b.listing {
		b.list(ctx, ask)
		ask = unanswered()
	}
	client, clientErr := personProjects(b.lc)
	if clientErr == nil && len(ask) != 0 {
		clientErr = checkSharedAddress(ctx, configuredCredentialsServiceURL(b.lc))
	}
	for batch := range slices.Chunk(ask, personProjectsBatch) {
		var ans creds.PersonProjectsAnswer
		err := clientErr
		if err == nil {
			ans, err = client.PersonProjects(ctx, creds.PersonProjectsRequest{Repositories: batch})
		}
		if err == nil {
			for _, r := range ans.Repositories {
				b.got[r.Repository] = projectpolicy.RepoProject{Key: r.Key, UUID: r.UUID}
			}
			err = errors.New("the service did not answer for it")
		}
		for _, r := range batch {
			if _, ok := b.got[r]; !ok {
				b.failed[r] = &bbLookupError{repo: r, err: err}
			}
		}
	}
	if p, ok := b.got[canonical]; ok {
		return p, nil
	}
	return projectpolicy.RepoProject{}, b.failed[canonical]
}

// list seeds from one listing of each workspace repos name. A failed listing,
// or a repository it does not carry, is left to the person route: neither says
// the repository is in no project. b.mu is held.
func (b *bbProjects) list(ctx context.Context, repos []string) {
	for _, repo := range repos {
		s := strings.Split(repo, "/")
		if len(s) != 3 || s[0] != "bitbucket" {
			continue
		}
		ws := s[1]
		if _, done := b.listed[ws]; done {
			continue
		}
		var projects []creds.PersonCheckBitbucketProject
		pc, err := appPersonCheck(b.lc)
		if err == nil {
			projects, _, err = pc.BitbucketRepositories(ctx, ws)
		}
		b.listed[ws] = err == nil
		for _, p := range projects {
			if p.UUID == "" {
				continue
			}
			for _, c := range p.Repositories {
				b.got[c] = projectpolicy.RepoProject{Key: p.Key, UUID: p.UUID}
			}
		}
	}
}

// publishedPins are the published policy's project pins: nil where it cannot
// be read, which matches by key and leaves the decision to the service.
func publishedPins(ctx context.Context, lc *localcfg.Config) map[string]string {
	p, _, err := projectPolicyRead(ctx, lc)
	if err != nil || p == nil {
		return nil
	}
	return p.BitbucketProjectPins
}

// bbProjects is this update's one resolver, reading the config as it now is.
func (r *initRun) bbProjects(lc *localcfg.Config) *bbProjects {
	if r.projects == nil {
		r.projects = newBBProjects(lc)
		r.projects.listing = true
	}
	r.projects.mu.Lock()
	defer r.projects.mu.Unlock()
	if lc != nil {
		r.projects.lc = lc
	}
	return r.projects
}

// retry forgets the failed lookups: the installation apply may have changed what
// an earlier ask read. A service move drops the whole resolver (serviceMoves).
func (b *bbProjects) retry() {
	if b == nil {
		return
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	clear(b.failed)
	maps.DeleteFunc(b.listed, func(_ string, answered bool) bool { return !answered })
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
