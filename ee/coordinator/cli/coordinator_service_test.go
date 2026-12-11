// SPDX-License-Identifier: LicenseRef-Fugaro-Subscription
// See ee/LICENSE for the terms.

package cli

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/github"
	"github.com/dimipaun/fugaro/internal/gitprov/httpfixture"
	"github.com/dimipaun/fugaro/internal/gitprov/providers"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// TestCoordinatorReadsThroughService: with no App key anywhere in the
// environment, the coordinator job reads GitHub on the token the service's read
// route mints (as the job) and Bitbucket through the service's proxy, which
// holds the Bitbucket token (D3903, D3910).
func TestCoordinatorReadsThroughService(t *testing.T) {
	for _, v := range []string{providers.EnvGitHubAppKey, providers.EnvGitHubAppKeyFile, providers.EnvBitbucketToken, providers.EnvCredentialsServiceURL} {
		t.Setenv(v, "")
	}
	srv := httpfixture.Serve(t, filepath.Join("testdata", "coordinator_read_token.json"))
	realOpen, realMint, realRevoke := openCoordinatorProvider, coordinatorMint, coordinatorRevoke
	setCoordinatorGitHubRoot(t, srv.URL)
	mint := setJobService(t)
	bbAPI := newBitbucketAPI(t, "acme", "legacy", 12)
	mint.proxyTo(bbAPI)

	f := newCoordinatorSweepFixture(t, []coordinatorRunSeed{{
		id: "20261013-100000-aaaa", pr: 12, prev: "20261012-090000-1111",
		branch: "fugaro/20261013-100000-aaaa", who: "someone@example.com",
		status: runstore.StatusSucceeded, prRef: 12, base: "main",
		files: []string{"internal/cli/exec.go"},
	}})
	setCoordinatorHost(t, realOpen)
	coordinatorMint, coordinatorRevoke = realMint, realRevoke

	if _, errOut, err := execute(t, "coordinator", "sweep"); err != nil {
		t.Fatalf("the tick with no App key: %v (stderr: %s)", err, errOut)
	}
	if view, stale := f.view(); view == nil || stale != nil {
		t.Fatalf("the GitHub repository was not read: view %v, marker %v", view, stale)
	}
	paths, bodies, idents := mint.asked()
	if len(paths) != 1 || paths[0] != github.ServiceReadPath || bodies[0] != `{"repository":"acme/app","app_id":"12345"}` ||
		idents[0] != "Bearer "+jobIdentity {
		t.Errorf("the service was asked %v %v as %v, want one GitHub read mint for acme/app as the job", paths, bodies, idents)
	}

	open, err := openCoordinatorProvider(os.Environ(), nil, func(string) {})
	if err != nil {
		t.Fatal(err)
	}
	src := coordinatorSweepMint(os.Getenv).bitbucketSource()("acme/legacy")
	p, _, err := open(context.Background(), gitprov.KindBitbucket, "acme/legacy", src)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.PullRequest(context.Background(), 12); err != nil {
		t.Fatal(err)
	}
	paths, _, idents = mint.asked()
	if want := bitbucketProxyPrefix + "/repositories/acme/legacy/pullrequests/12"; paths[len(paths)-1] != want ||
		idents[len(idents)-1] != "Bearer "+jobIdentity {
		t.Errorf("the Bitbucket read went to %v as %v, want %s as the job", paths, idents, want)
	}
	if got := bbAPI.tokens; len(got) != 1 || got[0] != "Bearer "+mint.tokenFor("acme/legacy") {
		t.Errorf("the Bitbucket API saw %v, want the token the service chose", got)
	}
}

// TestCoordinatorSettlesThroughService: the settle token is the settle route's,
// asked as the job with no App key in the environment, and a job that names no
// service or no App ID is refused before anything is read.
func TestCoordinatorSettlesThroughService(t *testing.T) {
	f := newCloudFixture(t)
	enrollSettleRepo(t, "acme/other", gitprov.KindGitHub)
	set := &task.ChangeSet{ID: settleSetID, Members: []task.ChangeSetMember{
		{Repo: "acme/app", RunID: settleSetID},
		{Repo: "acme/other", RunID: settleOtherID},
	}}
	seedSettleTask(t, f, "acme/app", appSlug, settleSetID, set)
	seedSettleMember(t, f, appSlug, "acme/app", settleSetID, settleAppHead, set)
	otherSlug := mustSlug(gitprov.KindGitHub, "acme/other")
	seedSettleTask(t, f, "acme/other", otherSlug, settleOtherID, set)
	seedSettleMember(t, f, otherSlug, "acme/other", settleOtherID, settleOtherHead, set)
	t.Setenv(providers.EnvGitHubAppKey, "")
	t.Setenv(providers.EnvGitHubAppKeyFile, "")

	t.Setenv(envCoordinatorCredentialsServiceURL, "")
	_, _, err := execute(t, "coordinator", "settle", "--change-set", settleSetID, "--repo", "acme/app")
	if err == nil || !strings.Contains(err.Error(), envCoordinatorCredentialsServiceURL) {
		t.Fatalf("no service = %v, want a refusal naming %s", err, envCoordinatorCredentialsServiceURL)
	}

	hostLog := &settleLog{}
	root := newSettleMintServer(t)
	setCoordinatorGitHubRoot(t, root.srv.URL)
	svc := newSettleService(t)
	t.Setenv(providers.EnvGitHubAppID, "")
	if _, _, err := execute(t, "coordinator", "settle", "--change-set", settleSetID, "--repo", "acme/app"); err == nil ||
		!strings.Contains(err.Error(), providers.EnvGitHubAppID) {
		t.Fatalf("no App ID = %v, want a refusal naming %s", err, providers.EnvGitHubAppID)
	}
	t.Setenv(providers.EnvGitHubAppID, appIDFixture)

	host := settleHost(hostLog, "acme/app", settleAppHead)
	other := settleHost(hostLog, "acme/other", settleOtherHead)
	setSettleHosts(t, map[string]*settleHostProvider{"acme/app": host, "acme/other": other})
	out, _, err := execute(t, "coordinator", "settle", "--change-set", settleSetID, "--repo", "acme/app")
	if err != nil {
		t.Fatalf("settle: %v", err)
	}
	if !strings.Contains(out, "settled") || host.Snapshot().PRs[0].Draft {
		t.Errorf("the set was not settled: %q", out)
	}
	calls := svc.calls()
	if len(calls) != 1 || calls[0].ident != "Bearer "+jobIdentity || !slices.Equal(calls[0].Members, []creds.SettleMember{
		{Repository: "acme/app", Number: 1, HeadSHA: settleAppHead},
		{Repository: "acme/other", Number: 1, HeadSHA: settleOtherHead},
	}) {
		t.Errorf("the service was asked %+v, want one settle mint for the members as the job", calls)
	}
	if tok, _, _ := host.source().Token(context.Background(), 0); tok != settleFixtureToken {
		t.Errorf("the member was written with %q, want the service's settle token", tok)
	}
}
