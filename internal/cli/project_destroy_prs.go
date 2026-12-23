package cli

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"slices"
	"sync"
	"time"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// openDestroyProvider is OpenProvider, a test seam for destroy's reads.
var openDestroyProvider = OpenProvider

const destroyPRRead = "listing a project's open pull requests"

type destroyPR struct {
	slug, repo, url string
	number          int
}

// printOpenPullRequests lists the pull requests the project's run records name
// that the host still says are open (D4848). It never refuses: what cannot be
// read is printed as unknown.
func printOpenPullRequests(ctx context.Context, out io.Writer, lc *localcfg.Config) {
	prs, err := recordedPullRequests(ctx, lc)
	if err != nil {
		fmt.Fprintf(out, "open pull requests: unknown for some or all runs: %s\n", oneLine(err.Error()))
	}
	opener := serviceRepoOpener(lc, openDestroyProvider, destroyPRRead, nil)
	providers := map[string]gitprov.Provider{}
	for _, pr := range prs {
		p, seen := providers[pr.slug]
		if !seen {
			for _, kind := range config.Providers {
				if slug, err := task.Slug(kind, pr.repo); err == nil && slug == pr.slug {
					p, _, err = opener(ctx, kind, pr.repo)
					if err != nil {
						p = nil
					}
				}
			}
			providers[pr.slug] = p
		}
		state := "unknown"
		if p != nil {
			if info, err := p.PullRequest(ctx, pr.number); err == nil {
				state = string(info.State)
			}
		}
		if state == string(gitprov.PROpen) || state == "unknown" {
			fmt.Fprintf(out, "pull request %s: %s#%d %s\n", state, oneLine(pr.repo), pr.number, oneLine(pr.url))
		}
	}
}

// recordedPullRequests is every pull request a run record in the runs bucket
// names, once each. An error comes with what could be read.
func recordedPullRequests(ctx context.Context, lc *localcfg.Config) ([]destroyPR, error) {
	b, err := blobx.Open(ctx, lc.BucketURL())
	if err != nil {
		return nil, err
	}
	defer b.Close()
	slugs, err := runstore.ListSlugs(ctx, b.Bucket)
	if err != nil {
		return nil, err
	}
	var (
		mu     sync.Mutex
		wg     sync.WaitGroup
		failed error
		found  = map[string]destroyPR{}
		limit  = make(chan struct{}, 16)
	)
	for _, slug := range slugs {
		ids, err := runstore.ListRunIDs(ctx, b.Bucket, slug, time.Time{})
		if err != nil {
			mu.Lock()
			failed = cmp.Or(failed, err)
			mu.Unlock()
			continue
		}
		for _, id := range ids {
			limit <- struct{}{}
			wg.Go(func() {
				defer func() { <-limit }()
				rec, err := runstore.Open(b.Bucket, slug, id).ReadRecord(ctx)
				mu.Lock()
				defer mu.Unlock()
				switch {
				case errors.Is(err, runstore.ErrNotFound):
				case err != nil:
					failed = cmp.Or(failed, err)
				case rec.PR != nil && rec.PR.Number > 0:
					found[fmt.Sprintf("%s#%09d", slug, rec.PR.Number)] = destroyPR{slug: slug, repo: rec.Repo, url: rec.PR.URL, number: rec.PR.Number}
				}
			})
		}
	}
	wg.Wait()
	var out []destroyPR
	for _, key := range slices.Sorted(maps.Keys(found)) {
		out = append(out, found[key])
	}
	return out, failed
}
