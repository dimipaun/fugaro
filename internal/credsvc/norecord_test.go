package credsvc

import (
	"context"
	"net/http"
	"slices"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/routing"
)

// candidatesFor runs the service's own candidate walk for the fixture's
// repository and returns what the call may be offered. It is the one function
// that decides which credentials a call is served by, so the order below is
// stated over its answer rather than over a served call.
func (s *svc) candidatesFor(t *testing.T) ([]creds.Credential, []Tried, error) {
	t.Helper()
	b, err := s.server.cfg.Bundles.Load(context.Background())
	if err != nil {
		t.Fatalf("loading the fixture's own bundle: %v", err)
	}
	id := Identity{Slug: s.slug, JobClass: ClassRepository}
	cands, _, _, skipped, err := s.server.candidates(context.Background(), id, testRepo, s.policy.shared, b)
	return cands, skipped, err
}

// TestAClaudeCallIsServedAnAccountAndThenTheKey: what serves a Claude call is
// the tier's own order, and nothing a repository RECORDED (R4, R7). The fixture
// offers the installation's two tier-A accounts and the project's paid key
// alike, so the call is served an account — every tier-A credential is ahead of
// the key, and the key is offered rather than withheld, which is what a call
// falls to when no account can serve it (the test below).
func TestAClaudeCallIsServedAnAccountAndThenTheKey(t *testing.T) {
	s := newSvc(t)
	want := []creds.Credential{
		{Name: config.DefaultClaudeAccount, Tier: creds.TierA},
		{Name: testAccount, Tier: creds.TierA},
		{Name: config.AnthropicSecret, Tier: creds.TierB},
	}
	got, skipped, err := s.candidatesFor(t)
	if err != nil {
		t.Fatalf("candidates: %v", err)
	}
	if len(got) != len(want) {
		t.Fatalf("the call was offered %v; want every credential of the bundle %v", got, want)
	}
	for i, c := range got {
		if c.Name != want[i].Name || c.Tier != want[i].Tier {
			t.Fatalf("the call was offered %v; want %v — the accounts first and the key after them", got, want)
		}
	}
	if len(skipped) != 0 {
		t.Fatalf("the call reported %v as dropped; want nothing dropped: one credential is not taken away by another", skipped)
	}

	// The end-to-end half: the call is served an account, not the key.
	resp, body := s.call(t, callBody("served-order"))
	if resp.StatusCode != 200 {
		t.Fatalf("the answer is %d: %s", resp.StatusCode, body)
	}
	if n := s.up.Count(); n != 1 {
		t.Fatalf("the upstream saw %d requests, want the one this call was forwarded as", n)
	}
	placed, ok := s.state.placed(s.credsRun())
	if !ok || placed == "" {
		t.Fatal("the call was served no credential at all")
	}
	if placed == config.AnthropicSecret {
		t.Error("the call was served the project's paid key while an account was available, and an account is ahead of the key")
	}
}

// TestAClaudeCallIsServedTheKeyWhenNoAccountIsAvailable: with every account of
// the pool held, the chain's next source — the repository's own paid key —
// serves. It is D152's second half read where T3a leaves it (R4): which
// credential a call goes out on is the routing table's chain, and the paid key
// is a source of that chain rather than a tier the cascade falls to. The call
// carries the stage header, which is what makes the answer name the source it
// was served from and whether it was the chain's first (R24, F57).
func TestAClaudeCallIsServedTheKeyWhenNoAccountIsAvailable(t *testing.T) {
	pool := teamPool("")
	table := routing.Table{{Match: testModel, Chain: []routing.Source{
		{Kind: routing.KindPool, Pool: pool.Name}, chainKey(),
	}}}
	s := chainFixture(t, table, pool)
	held := s.now.Add(6 * time.Hour)
	s.hold(testPoolCredential, s.now.Add(-time.Minute), held)
	s.hold(testSecondPoolCredential, s.now.Add(-time.Minute), held)

	resp, body := s.call(t, callBody("served-key"), func(r *http.Request) {
		r.Header.Set(HeaderStage, "coder")
	})
	if resp.StatusCode != 200 {
		t.Fatalf("the answer is %d, want the key's 200: %s", resp.StatusCode, body)
	}
	if n := s.up.Count(); n != 1 {
		t.Fatalf("the upstream saw %d requests, want the one this call was forwarded as", n)
	}
	if got := resp.Header.Get(HeaderTier); got != TierB {
		t.Errorf("%s = %q, want %q: the paid key served", HeaderTier, got, TierB)
	}
	own := repoEntryKeyFor(t, "github", testRepoPath, config.AnthropicKeyAccount)
	if got := resp.Header.Get(HeaderCredential); got != own {
		t.Errorf("%s = %q, want %q: the chain's anthropic source reads the repository's own entry", HeaderCredential, got, own)
	}
	if got := resp.Header.Get(HeaderFallback); got != FallbackYes {
		t.Errorf("%s = %q, want %q: the key is the chain's second source, so the call is a fallback",
			HeaderFallback, got, FallbackYes)
	}
}

// leftoverDB is the installation's database holding ONE leftover node: the
// creds/repoauth/<slug> record a release before this one wrote and left behind.
// It answers the state reads with "nothing there" — which is what an
// installation that holds no mark, no lease and no placement answers — and it
// counts every path it is asked for, so a test can say whether the record was
// read at all.
type leftoverDB struct {
	path  string
	reads []string
}

func (d *leftoverDB) GetETag(_ context.Context, path string, _ any) (string, bool, error) {
	d.reads = append(d.reads, path)
	return "", false, nil
}

func (d *leftoverDB) PutIfMatch(context.Context, string, string, any) error { return nil }

func (d *leftoverDB) Patch(context.Context, string, map[string]any) error { return nil }

// TestALeftoverAuthRecordIsIgnored: a repository whose database still holds a
// creds/repoauth/<slug> node is served exactly as one whose database holds
// none, whatever that node says. The service has no reader for it — the state
// it is built with is creds.CascadeState, whose methods reach the marks, the
// leases, a placement and the tie-breaker, and none of them names a
// repository's auth — so the node is not consulted, which is why an
// installation that upgraded from a release that wrote unlocked ones keeps
// serving its runs (CLAUDE.md: independent components ignore what they do not
// know).
func TestALeftoverAuthRecordIsIgnored(t *testing.T) {
	plain := newSvc(t)
	want, _, err := plain.candidatesFor(t)
	if err != nil {
		t.Fatalf("candidates: %v", err)
	}
	if len(want) < 2 {
		t.Fatalf("the fixture's bundle holds %v, so this test cannot tell an ignored record from a read one", want)
	}

	// The record the release behind wrote for `api-key` and the one it wrote
	// for `cascade`, spelled as its nodes were: the two the plan names as
	// served exactly as a repository with no record at all.
	for _, auth := range []string{"api-key", "cascade", "oauth"} {
		t.Run(auth, func(t *testing.T) {
			db := &leftoverDB{path: "creds/repoauth/" + plain.slug}
			s := newSvcWith(t, func(_ *svc, cfg *Config) {
				cfg.State = &creds.RTDBStore{DB: db}
			})
			got, _, err := s.candidatesFor(t)
			if err != nil {
				t.Fatalf("candidates: %v", err)
			}
			if !slices.Equal(got, want) {
				t.Errorf("a repository whose database records %q was offered %v; want the whole bundle %v, as one with no record", auth, got, want)
			}
			if slices.Contains(db.reads, "creds/repoauth/"+plain.slug) {
				t.Errorf("the service read the leftover %s node; nothing about a call's reach is decided from a repository's recorded auth any more", db.path)
			}
		})
	}
}
