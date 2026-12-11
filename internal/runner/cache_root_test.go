package runner_test

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/cache"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/gateway/anthropicfake"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// openedCacheRoot opens the run's bucket as the launch left it and returns
// the root OpenRunBucket chose for the runtime cache.
func openedCacheRoot(t *testing.T, cfg runner.RunBucketConfig) string {
	t.Helper()
	var root string
	cfg.CacheRoot = &root
	b, _, err := runner.OpenRunBucket(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	b.Close()
	return root
}

func TestCacheRootFollowsTheRoute(t *testing.T) {
	b := newCascade(t, cascadeConfig(t), &cascadeService{})
	custom, err := mintClaimed(t, b, claimedClaims("app"), time.Now())
	if err != nil {
		t.Fatal(err)
	}

	t.Run("no ticket", func(t *testing.T) {
		cfg := bucketConfigFor(t, b, "")
		cfg.Backend.Ticket = ""
		if got := openedCacheRoot(t, cfg); got != "" {
			t.Errorf("root = %q, want none (cache/): the job's own account has no cache2/", got)
		}
	})

	t.Run("no storage route", func(t *testing.T) {
		answerClaimAndNoStorage(t, b, func(int, http.Header, []byte) anthropicfake.Reply { return claimAnswer(t, custom) })
		if got := openedCacheRoot(t, bucketConfigFor(t, b, "")); got != "" {
			t.Errorf("root = %q, want none (cache/): the job's own account has no cache2/", got)
		}
	})

	t.Run("storage token", func(t *testing.T) {
		model := b.fake.Func
		b.fake.Func = func(r *http.Request, body []byte) anthropicfake.Reply {
			switch r.URL.Path {
			case identitywire.ClaimPath:
				return claimAnswer(t, custom)
			case credsvc.StorageTokenPath:
				data, err := json.Marshal(identitywire.StorageTokenAnswer{
					Token: "storage-token-stand-in", ExpiresAt: time.Now().Add(time.Hour),
					Prefixes: identitywire.StoragePrefixes(repoSlug),
				})
				if err != nil {
					t.Fatal(err)
				}
				return anthropicfake.Reply{Header: jsonHeader(), Body: string(data)}
			}
			return model(r, body)
		}
		cfg := bucketConfigFor(t, b, "")
		cfg.URL = "gs://runs-stand-in"
		got := openedCacheRoot(t, cfg)
		if got != identitywire.StorageCacheRoot {
			t.Fatalf("root = %q, want %q: the token reaches no other", got, identitywire.StorageCacheRoot)
		}
		// The slug the cache names objects by is the one the token's
		// boundary is cut from.
		s := &cache.Store{Slug: runstore.Open(nil, cfg.Slug, cfg.RunID).Slug(), Workflow: "app", Root: got}
		obj := s.ObjectKey("k1")
		for _, p := range identitywire.StoragePrefixes(cfg.Slug) {
			if strings.HasPrefix(obj, p) {
				return
			}
		}
		t.Errorf("cache object %s is outside the token's prefixes", obj)
	})
}
