package cli

//fugaro:labels update

import (
	"bytes"
	"context"
	"fmt"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/providers"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/repofiles"
)

// agentReads makes the session a coding agent's and answers its two openers,
// lift's and the job step's, with open. The shared enrolled opener fails the
// test.
func agentReads(t *testing.T, open func(repo string) (gitprov.Provider, error)) {
	t.Helper()
	clearAgentMarkers(t)
	t.Setenv("CLAUDECODE", "1")
	t.Setenv(providers.EnvGitHubAppID, "12345")
	oldURL, oldLift, oldJobs, oldShared := repoServiceURL, openCatalogProvider, openRepoJobFiles, enrolledReadOpener
	t.Cleanup(func() {
		repoServiceURL, openCatalogProvider, openRepoJobFiles, enrolledReadOpener = oldURL, oldLift, oldJobs, oldShared
	})
	repoServiceURL = func(*localcfg.Config, string) string { return credentialsServiceURL }
	seam := func([]string, func(string)) (string, gitprov.Opener, error) {
		return "", func(_ context.Context, _, repo string) (gitprov.Provider, []string, error) {
			p, err := open(repo)
			return p, nil, err
		}, nil
	}
	openCatalogProvider, openRepoJobFiles = seam, seam
	enrolledReadOpener = func(*cloudEnv) gitprov.Opener {
		t.Error("an agent's session used the shared opener")
		_, open, _ := seam(nil, nil)
		return open
	}
}

func agentRepos(n int) *localcfg.Config {
	lc := &localcfg.Config{Repos: map[string]localcfg.Repo{}}
	for i := range n {
		lc.Repos[fmt.Sprintf("acme/app%02d", i)] = localcfg.Repo{Provider: gitprov.KindGitHub}
	}
	return lc
}

func TestLiftReadsItsListAtOnceInAnAgentSession(t *testing.T) {
	const n = 3
	var opened atomic.Int32
	all := make(chan struct{})
	agentReads(t, func(string) (gitprov.Provider, error) {
		if opened.Add(1) == n {
			close(all)
		}
		select {
		case <-all:
			return &onceRepo{}, nil
		case <-time.After(5 * time.Second):
			return nil, fmt.Errorf("the other repositories were not opened")
		}
	})
	e := rereadEngine(t)
	e.lc = agentRepos(n)
	read, patterns, err := readLiftRepositories(t.Context(), e, e.lc, []string{"github/acme/*"})
	if err != nil {
		t.Fatal(err)
	}
	if len(read) != n || len(patterns) != 1 {
		t.Fatalf("read %d repositories and %d patterns, want %d and 1", len(read), len(patterns), n)
	}
	for i, r := range read {
		if want := fmt.Sprintf("acme/app%02d", i); r.Repo != want || r.Unreadable != "" || len(r.Config) == 0 {
			t.Errorf("repository %d = %s, unreadable %q; want %s, read", i, r.Repo, r.Unreadable, want)
		}
	}
}

func TestLiftInAnAgentSessionStopsAtAThrottle(t *testing.T) {
	var opened atomic.Int32
	agentReads(t, func(string) (gitprov.Provider, error) {
		opened.Add(1)
		return limitedRepo{&onceRepo{}, true}, nil
	})
	e := rereadEngine(t)
	var out bytes.Buffer
	e.r.w = &out
	e.lc = agentRepos(20)
	read, _, err := readLiftRepositories(t.Context(), e, e.lc, nil)
	if err != nil {
		t.Fatal(err)
	}
	// Only the reads already in flight at the first throttle are made.
	if got := opened.Load(); got > 8 {
		t.Errorf("lift opened %d repositories, want 8 at most", got)
	}
	p := &liftPlan{}
	for _, r := range read {
		if r.Throttled == nil || !r.Throttled.Equal(throttleUntil) {
			t.Fatalf("%s carries the retry time %v, want %v", r.Repo, r.Throttled, throttleUntil)
		}
		p.throttled = append(p.throttled, *r.Throttled)
	}
	p.nameUnlisted(nil, read)
	(&liftStage{e: e}).say(p)
	if want := strings.Replace(throttleLine, "%s", "20 repositories", 1); out.String() != want {
		t.Errorf("out = %q, want %q", out.String(), want)
	}
}

func TestAgentJobReadsAreCounted(t *testing.T) {
	readers := map[string]func(*testing.T, *initEngine) int{
		"jobs": func(t *testing.T, e *initEngine) int { return len(e.checkoutJobRepos(t.Context())) },
		"lift": func(t *testing.T, e *initEngine) int {
			read, _, err := readLiftRepositories(t.Context(), e, e.lc, nil)
			if err != nil {
				t.Fatal(err)
			}
			return len(read)
		},
	}
	for name, read := range readers {
		for repos, counted := range map[int]bool{1: false, 2: true} {
			t.Run(fmt.Sprintf("%s/%d", name, repos), func(t *testing.T) {
				e, out := progressEngine(updateDoor.name)
				e.lc = agentRepos(repos)
				agentReads(t, func(string) (gitprov.Provider, error) {
					// The count's text shows at the next redraw, which a second
					// step forces.
					e.r.rep.Step("").Abandon()
					return nil, repofiles.Throttled{Until: throttleUntil}
				})
				if n := read(t, e); n != repos {
					t.Fatalf("read %d repositories, want %d", n, repos)
				}
				if got := strings.Contains(out.String(), fmt.Sprintf("Reading repositories 0/%d", repos)); got != counted {
					t.Errorf("counted = %v, want %v: %q", got, counted, out.String())
				}
				if s := termText(out.String()); strings.Contains(s, "Reading") {
					t.Errorf("the count is still on the screen: %q", s)
				}
			})
		}
	}
}
