package cli

//fugaro:labels project

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/blobx"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/fake"
	"github.com/dimipaun/fugaro/internal/gitprov/providers"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// destroyPRRig is a destroy rig with a credentials service, run records naming
// pull requests, and a fake host.
func destroyPRRig(t *testing.T, open func(context.Context, string, string) (gitprov.Provider, []string, error)) *destroyRig {
	t.Helper()
	r := newDestroyRig(t)
	catalogClearProviderEnv(t)
	t.Setenv(providers.EnvGitHubAppID, catalogBuildAppID)
	t.Setenv(providers.EnvGitHubAppKey, catalogAppKeyPlaceholder)
	r.f.appendConfig(t, "credentials_service:\n  url: "+credentialsServiceURL+"\n")
	was := openDestroyProvider
	t.Cleanup(func() { openDestroyProvider = was })
	openDestroyProvider = func([]string, func(string)) (string, gitprov.Opener, error) { return "", open, nil }
	b, err := blobx.Open(context.Background(), "file://"+r.f.runsDir())
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	// Two runs of one pull request, an open one, a merged one and a run with none.
	for id, pr := range map[string]int{
		"20261222-090000-aaaa": 7, "20261222-090001-bbbb": 7,
		"20261222-090002-cccc": 8, "20261222-090003-dddd": 0,
	} {
		rec := &runstore.Record{Version: 1, RunID: id, Repo: "acme/app"}
		if pr != 0 {
			rec.PR = &runstore.PRRef{Number: pr, URL: fmt.Sprintf("https://example.test/pr/%d", pr)}
		}
		if err := runstore.Open(b.Bucket, appSlug, id).WriteRecord(context.Background(), rec); err != nil {
			t.Fatal(err)
		}
	}
	return r
}

func TestProjectDestroyListsOpenPullRequests(t *testing.T) {
	p := &fake.Provider{Repo: "acme/app", State: fake.State{PRs: []fake.PRState{
		{Number: 7, State: gitprov.PROpen}, {Number: 8, State: gitprov.PRMerged},
	}}}
	r := destroyPRRig(t, func(context.Context, string, string) (gitprov.Provider, []string, error) { return p, nil, nil })
	out, err := r.run(t, "proj-1234\n")
	if err != nil {
		t.Fatalf("%v\n%s", err, out)
	}
	if n := strings.Count(out, "pull request open: acme/app#7 https://example.test/pr/7"); n != 1 || strings.Contains(out, "#8") {
		t.Errorf("want #7 once and no #8:\n%s", out)
	}
}

func TestProjectDestroyHostFailureSaysUnknown(t *testing.T) {
	r := destroyPRRig(t, func(context.Context, string, string) (gitprov.Provider, []string, error) {
		return nil, nil, errors.New("the host is down")
	})
	out, err := r.run(t, "proj-1234\n")
	if err != nil || r.apply != 1 {
		t.Fatalf("applied %d: %v\n%s", r.apply, err, out)
	}
	for _, want := range []string{"pull request unknown: acme/app#7", "pull request unknown: acme/app#8"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
}
