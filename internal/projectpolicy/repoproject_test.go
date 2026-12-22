package projectpolicy

import (
	"context"
	"encoding/json"
	"errors"
	"maps"
	"testing"
)

func TestProjectPatternSplits(t *testing.T) {
	ws, key, repo, ok := ProjectPattern("bitbucket/acme/core/app-*")
	if !ok || ws != "acme" || key != "core" || repo != "app-*" {
		t.Fatalf("ProjectPattern = %q %q %q %v", ws, key, repo, ok)
	}
	for _, p := range []string{
		"", "*", "bitbucket/acme/*", "bitbucket/acme/app",
		"github/acme/core/*", "*/acme/core/*",
		"bitbucket/*/core/*", "bitbucket/acme/*/*", "bitbucket/acme/co*/*",
		"bitbucket//core/*", "bitbucket/acme//*", "bitbucket/acme/core/",
		"bitbucket/acme/core/app/x",
	} {
		if _, _, _, ok := ProjectPattern(p); ok {
			t.Errorf("ProjectPattern(%q) accepted", p)
		}
	}
}

type fakeResolver struct {
	proj  RepoProject
	err   error
	calls int
}

func (f *fakeResolver) RepoProject(context.Context, string) (RepoProject, error) {
	f.calls++
	return f.proj, f.err
}

func TestAdmitRepoInStubAsksResolver(t *testing.T) {
	const repo = "bitbucket/acme/app"
	boom := errors.New("boom")
	for _, c := range []struct {
		name     string
		patterns []string
		repo     string
		r        fakeResolver
		ok       bool
		err      error
		calls    int
	}{
		{"by key, any case", []string{"bitbucket/acme/core/*"}, repo, fakeResolver{proj: RepoProject{Key: "CORE"}}, true, nil, 1},
		{"other project", []string{"bitbucket/acme/core/*"}, repo, fakeResolver{proj: RepoProject{Key: "ARCH"}}, false, nil, 1},
		{"no project", []string{"bitbucket/acme/core/*"}, repo, fakeResolver{}, false, nil, 1},
		{"other repo segment", []string{"bitbucket/acme/core/web"}, repo, fakeResolver{proj: RepoProject{Key: "core"}}, false, nil, 1},
		{"resolver error", []string{"bitbucket/acme/core/*"}, repo, fakeResolver{err: boom}, false, boom, 1},
		{"plain pattern decides first", []string{"bitbucket/acme/core/*", "bitbucket/acme/*"}, repo, fakeResolver{err: boom}, true, nil, 0},
		{"another workspace", []string{"bitbucket/other/core/*"}, repo, fakeResolver{err: boom}, false, nil, 0},
		{"github repo", []string{"bitbucket/acme/core/*"}, "github/acme/app", fakeResolver{err: boom}, false, nil, 0},
	} {
		got, err := AdmitRepoIn(context.Background(), &c.r, c.patterns, nil, c.repo)
		if got != c.ok || !errors.Is(err, c.err) || c.r.calls != c.calls {
			t.Errorf("%s: got %v, %v, %d calls", c.name, got, err, c.r.calls)
		}
	}
	if ok, err := AdmitRepoIn(context.Background(), nil, []string{"bitbucket/acme/core/*"}, nil, repo); ok || err != nil {
		t.Errorf("nil resolver: got %v, %v", ok, err)
	}
}

func TestProjectPinsRoundTripThroughRTDB(t *testing.T) {
	_, db := readDB(t)
	ctx := context.Background()
	p, _, err := Decode([]byte(readPolicy))
	if err != nil {
		t.Fatal(err)
	}
	p.BitbucketProjectPins = ProjectPins{"acme/core": "{u1}", "acme/old": ""}
	var raw json.RawMessage
	etag, _, err := db.GetETag(ctx, PathShared(), &raw)
	if err != nil {
		t.Fatal(err)
	}
	if err := db.PutIfMatch(ctx, PathShared(), etag, p); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Get(ctx, PathShared(), &raw); err != nil {
		t.Fatal(err)
	}
	got, _, err := Decode(raw)
	if err != nil || !maps.Equal(got.BitbucketProjectPins, p.BitbucketProjectPins) {
		t.Fatalf("read back %v, %v from %s", got, err, raw)
	}
	for _, twice := range []string{`{"acme/core":"a","acme%2Fcore":"b"}`, `{"acme%2Fcore":"a","acme%2FCORE":"b"}`, `{"acme%2Fcore":"a","acme%2Fcore":"b"}`} {
		var pins ProjectPins
		if err := json.Unmarshal([]byte(twice), &pins); err == nil {
			t.Errorf("%s accepted", twice)
		}
	}
}
