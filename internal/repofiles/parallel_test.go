package repofiles

// The reads of several repositories at once: the bound, the order, a throttle,
// cancellation, the progress calls and the paths-only read.

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"sync"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
)

// flight counts the reads in flight. each runs inside every repository's first
// call, and its error is that call's.
type flight struct {
	mu                 sync.Mutex
	now, most, started int
	each               func(ctx context.Context, repo string) error
}

type flying struct {
	gitprov.Provider
	f    *flight
	repo string
}

func (p flying) Repository(ctx context.Context) (gitprov.RepoInfo, error) {
	f := p.f
	f.mu.Lock()
	f.now++
	f.started++
	f.most = max(f.most, f.now)
	f.mu.Unlock()
	defer func() { f.mu.Lock(); f.now--; f.mu.Unlock() }()
	if err := f.each(ctx, p.repo); err != nil {
		return gitprov.RepoInfo{}, err
	}
	return gitprov.RepoInfo{DefaultBranch: "main"}, nil
}
func (p flying) Contents(context.Context, string, string) ([]byte, error) {
	return []byte(p.repo), nil
}
func (p flying) Commit(context.Context, string) (string, error) { return fakeSHA, nil }
func (p flying) Tree(context.Context, string, string, gitprov.TreeLimit) ([]gitprov.TreeFile, error) {
	return nil, nil
}

func (f *flight) open(_ context.Context, _, repo string) (gitprov.Provider, []string, error) {
	return flying{f: f, repo: repo}, nil, nil
}

func (f *flight) counts() (now, most, started int) {
	f.mu.Lock()
	defer f.mu.Unlock()
	return f.now, f.most, f.started
}

// awaitFull waits, briefly, for atOnce reads to have started.
func (f *flight) awaitFull() {
	for range 500 {
		if _, _, started := f.counts(); started >= atOnce {
			return
		}
		time.Sleep(time.Millisecond)
	}
}

func many(n int) []Listed {
	var out []Listed
	for i := range n {
		out = append(out, Listed{Repo: fmt.Sprintf("acme/r%02d", i), Provider: "github"})
	}
	return out
}

// held blocks until release closes, or fails the read after 5s.
func held(ctx context.Context, release <-chan struct{}) error {
	select {
	case <-release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(5 * time.Second):
		return errors.New("never released")
	}
}

// eightAtOnce holds every read until atOnce are in flight and a moment passed
// in which a ninth could have started.
func eightAtOnce(t *testing.T, read func(*flight) ([]Repo, error)) {
	t.Helper()
	release := make(chan struct{})
	f := &flight{each: func(ctx context.Context, _ string) error { return held(ctx, release) }}
	go func() {
		defer close(release)
		f.awaitFull()
		time.Sleep(20 * time.Millisecond)
	}()
	repos, err := read(f)
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range repos {
		if r.Unread != "" {
			t.Fatalf("%s: %s", r.Repo, r.Unread)
		}
	}
	if _, most, _ := f.counts(); most != 8 {
		t.Errorf("%d reads at once, want 8", most)
	}
}

func TestReadAtMostEightAtOnce(t *testing.T) {
	eightAtOnce(t, func(f *flight) ([]Repo, error) {
		repos, _, err := Read(context.Background(), Input{Repos: many(20)}, f.open)
		return repos, err
	})
}

func TestReadKeepsTheListedOrder(t *testing.T) {
	// The first repository answers last.
	release := make(chan struct{})
	f := &flight{each: func(ctx context.Context, repo string) error {
		if repo == "acme/r00" {
			return held(ctx, release)
		}
		return nil
	}}
	in := Input{Repos: many(12), Progress: func(n, total int) {
		if n == total-1 {
			close(release)
		}
	}}
	repos, _, err := Read(context.Background(), in, f.open)
	if err != nil {
		t.Fatal(err)
	}
	for i, l := range in.Repos {
		if repos[i].Repo != l.Repo || string(repos[i].YAML) != l.Repo {
			t.Errorf("answer %d = %s holding %q, want %s", i, repos[i].Repo, repos[i].YAML, l.Repo)
		}
	}
}

// throttledFirst reads 20 repositories whose first is throttled at once, while
// the rest of the first eight wait for that answer to be in.
func throttledFirst(t *testing.T, stop bool) ([]Repo, int) {
	t.Helper()
	release := make(chan struct{})
	f := &flight{}
	f.each = func(ctx context.Context, repo string) error {
		if repo == "acme/r00" {
			f.awaitFull()
			return Throttled{Until: time.Now().Add(time.Hour)}
		}
		return held(ctx, release)
	}
	in := Input{Repos: many(20), StopOnThrottle: stop, Progress: func(n, _ int) {
		if n == 1 {
			close(release)
		}
	}}
	repos, _, err := Read(context.Background(), in, f.open)
	if err != nil {
		t.Fatal(err)
	}
	_, _, started := f.counts()
	return repos, started
}

func TestReadGoesOnAfterAThrottle(t *testing.T) {
	repos, started := throttledFirst(t, false)
	if started != 20 || repos[0].Throttle == nil {
		t.Fatalf("%d started, first %+v, want all 20 and a throttle", started, repos[0])
	}
	for _, r := range repos[1:] {
		if r.Unread != "" || r.Throttle != nil {
			t.Errorf("%s: unread %q, want it read", r.Repo, r.Unread)
		}
	}
}

func TestReadStopsAfterAThrottleWhenAsked(t *testing.T) {
	repos, started := throttledFirst(t, true)
	if started != atOnce {
		t.Errorf("%d started, want %d", started, atOnce)
	}
	for i, r := range repos {
		skipped := i == 0 || i >= atOnce
		if skipped != (r.Throttle != nil && *r.Throttle == *repos[0].Throttle && r.Unread != "" && r.YAML == nil) || r.Repo == "" {
			t.Errorf("answer %d = %+v, want throttled %v", i, r, skipped)
		}
	}
}

func TestReadCancelledReturns(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	f := &flight{}
	f.each = func(ctx context.Context, _ string) error {
		if now, _, _ := f.counts(); now == atOnce {
			cancel()
		}
		return held(ctx, nil)
	}
	_, _, err := Read(ctx, Input{Repos: many(20)}, f.open)
	if !errors.Is(err, context.Canceled) {
		t.Errorf("err = %v, want the cancellation", err)
	}
	if now, _, started := f.counts(); now != 0 || started != atOnce {
		t.Errorf("%d in flight after the return, %d started; want 0 and %d", now, started, atOnce)
	}
}

func TestReadReportsProgress(t *testing.T) {
	var calls []string
	f := &flight{each: func(context.Context, string) error { return nil }}
	// Unguarded on purpose: -race fails this if calls overlap.
	in := Input{Repos: many(12), Progress: func(n, total int) { calls = append(calls, fmt.Sprintf("%d/%d", n, total)) }}
	if _, _, err := Read(context.Background(), in, f.open); err != nil {
		t.Fatal(err)
	}
	var want []string
	for i := range 13 {
		want = append(want, fmt.Sprintf("%d/12", i))
	}
	if !slices.Equal(calls, want) {
		t.Errorf("calls = %q, want %q", calls, want)
	}
}

func TestReadPathsAtTheHeldCommit(t *testing.T) {
	p := newRefs()
	open := opens(map[string]gitprov.Provider{"github/acme/app": p})
	held := Repo{Repo: "acme/app", Provider: "github", Branch: "trunk", Head: "abc", YAML: []byte("y"), Extra: make([]Extra, 1, 4)}
	held.Extra[0] = Extra{Path: backlogPath}
	unread := Repo{Repo: "acme/gone", Provider: "github", Unread: "why"}
	var total int
	got, err := ReadPaths(context.Background(), Input{Progress: func(_, n int) { total = n }},
		[]Want{{held, []string{settingsPath}}, {unread, []string{settingsPath}}, {Repo: held}}, open)
	if err != nil {
		t.Fatal(err)
	}
	r := got[0]
	if r.Unread != "" || r.Head != "abc" || string(r.YAML) != "y" || len(r.Extra) != 2 || len(files(r, settingsPath)) != 1 {
		t.Errorf("answer = %+v, want the held repository and the one path more", r)
	}
	if held.Extra[:2][1].Path != "" {
		t.Error("the held answer's slice was written to")
	}
	if got[1].Unread != "why" || len(got[2].Extra) != 1 || total != 1 {
		t.Errorf("others = %+v, total %d; want them as they came and one read", got[1:], total)
	}
	if !slices.Equal(p.reads, []string{"abc"}) || p.commits != nil {
		t.Errorf("read at %q, resolved %q; want one read at the held commit", p.reads, p.commits)
	}
}

func TestReadPathsAtMostEightAtOnce(t *testing.T) {
	eightAtOnce(t, func(f *flight) ([]Repo, error) {
		var want []Want
		for _, l := range many(20) {
			want = append(want, Want{Repo{Repo: l.Repo, Provider: l.Provider, Head: fakeSHA}, []string{"Dockerfile"}})
		}
		// A paths-only read makes no repository call, so the file read is
		// what is held.
		return ReadPaths(context.Background(), Input{}, want, func(ctx context.Context, kind, repo string) (gitprov.Provider, []string, error) {
			return atContents{flying{f: f, repo: repo}}, nil, nil
		})
	})
}

type atContents struct{ flying }

func (p atContents) Contents(ctx context.Context, _, _ string) ([]byte, error) {
	_, err := p.Repository(ctx)
	return []byte("FROM x\n"), err
}

// TestReadPathsCommitGoneIsUnread: a path's 404 at a commit the host no longer
// has is a failed read, not an absent file.
func TestReadPathsCommitGoneIsUnread(t *testing.T) {
	f := newBitServer(t, "acme/web")
	f.repo(nil, nil)
	delete(f.routes, f.at("/commit/"+bitSHA))
	got, err := ReadPaths(context.Background(), Input{}, []Want{{Repo{Repo: "acme/web", Provider: "bitbucket", Head: bitSHA}, []string{"Dockerfile"}}},
		opens(map[string]gitprov.Provider{"bitbucket/acme/web": f.provider(t)}))
	if err != nil || got[0].Unread == "" {
		t.Errorf("answer = %+v, %v; want it unread", got, err)
	}
}
