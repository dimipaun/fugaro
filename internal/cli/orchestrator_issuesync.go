package cli

// The daemon's issue-sync seams (B4, D2718): what `fugaro orchestrator run`
// hands its tick so that the standing backlog follows the open issues of the
// repositories `issue_sync` names.
//
// None of the sync's own rules is restated here — what is ingested, what a
// mirror marker means, which item adopts which issue are B4's
// (internal/issuesync). What this file answers is the three things only a
// running daemon has: the client each repository's issues are read and opened
// through, the published `issue_sync` block that names those repositories, and
// the standing backlog's node the patch lands on. The host behind the client is
// the installation's credentials service and not GitHub, because the service is
// the one holder of the App key (D2439): the daemon asks it for every listing
// and every creation, and no token is minted here at all.
//
// All three or none, as IssueSyncSeams.Set asks. None is the answer where the
// installation has nothing to reach the route with — no credentials service URL,
// or no daemon account to mint a token as because the installation's tfvars
// carry no orchestrator block (orchestratorIdentityToken's nil) — and where the
// project publishes no `issue_sync` block that decides anything. A tick with no
// seams ingests nothing and says nothing about it, which is the state every
// installation that has not opted in is in. A daemon that HAS both and cannot
// reach one repository is a different thing and never this: the refusal travels
// back through the client and the sync writes it as one line per cadence,
// because a daemon silently ingesting nothing with `issue_sync` published would
// be the failure nobody reads.

import (
	"context"
	"fmt"
	"reflect"
	"time"

	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/issuesync"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// orchestratorIssueSeams is the issue-sync seams this daemon's tick carries: the
// sync over one client per repository `issue_sync` names, the standing backlog's
// node the patch lands on, and the log the sync's failures go to.
//
// They are built when the daemon starts, and again when the block a cycle's
// policy read finds is not the one they were built from (refreshIssueSeams).
func (d *orchestratorDaemon) orchestratorIssueSeams(ctx context.Context) (orchestrator.IssueSyncSeams, error) {
	id := orchestratorIdentityOf(d.lc)
	identity := orchestratorIdentityToken(id)
	if identity == nil {
		return orchestrator.IssueSyncSeams{}, nil
	}
	published, _, err := projectPolicyRead(ctx, d.lc)
	if err != nil {
		return orchestrator.IssueSyncSeams{}, err
	}
	if published == nil || published.IssueSync.SetsNothing() {
		d.issueSyncBuilt = nil
		return orchestrator.IssueSyncSeams{}, nil
	}
	blk := published.IssueSync.GitHub
	adapters := make(map[string]issuesync.Adapter, len(blk.Repos))
	appIDs := make(map[string]string, len(blk.Repos))
	for _, repo := range blk.Repos {
		appID, err := d.issueAppID(repo)
		if err != nil {
			// One repository whose client cannot be built does not take the
			// others down with it: the sync walks the repositories it was
			// handed, and this one's adapter answers both of its acts with the
			// refusal, so the line is written per cadence — which is what tells
			// a person a repository they named is not being read — rather than
			// once at start-up or not at all.
			adapters[repo] = serviceIssueAdapter{err: err}
			continue
		}
		adapters[repo] = serviceIssueAdapter{breakers: d.breakers, issues: &creds.ServiceIssues{
			URL: id.url, Repository: repo, AppID: appID, IDToken: identity,
		}}
		appIDs[repo] = appID
	}
	backlog, err := orchestrator.NewNode(orchestrator.NodeOptions{
		DB: d.db, AgentID: d.id, Role: orchestrator.RoleOrchestrator,
		Shard: orchestrator.ShardBacklog, Lease: d.lease,
	})
	if err != nil {
		return orchestrator.IssueSyncSeams{}, userErr("%v", err)
	}
	if err := auditNode(d.db, d.id, backlog, d.warn); err != nil {
		return orchestrator.IssueSyncSeams{}, err
	}
	if d.syncLease == nil {
		driver, _ := d.lc.Me(ctx)
		if d.syncLease, err = orchestrator.NewLease(d.db, d.lc.Name, d.holder, driver, d.db.ServerNow); err != nil {
			return orchestrator.IssueSyncSeams{}, userErr("%v", err)
		}
	}
	log := orchestratorDaemonLog{id: d.id, w: d.warn}
	d.issueSyncBuilt = published.IssueSync
	return orchestrator.IssueSyncSeams{
		Sync: oneSync{lease: d.syncLease, next: &issuesync.Runner{
			Adapters: adapters, AppIDs: appIDs, Mirror: blk.MirrorOn(), Log: log,
		}},
		Backlog: backlog,
		Log:     log,
	}, nil
}

// oneSync has one daemon of the project sync the issues: two of them would open
// two issues for one backlog item.
type oneSync struct {
	lease *orchestrator.Lease
	next  orchestrator.IssueSyncer
}

func (s oneSync) Sync(ctx context.Context, backlog orchestrator.State, others []orchestrator.State, now time.Time) (orchestrator.Patch, error) {
	state, err := s.lease.Acquire(ctx)
	if err != nil || !state.Held {
		return orchestrator.Patch{}, err
	}
	return s.next.Sync(ctx, backlog, others, now)
}

// refreshIssueSeams rebuilds the seams when the project changed its issue_sync,
// so a change needs no restart. Rebuilding only then keeps the sync's own
// cadence, which its Runner holds. One that fails keeps the seams there are and
// is tried again next cycle.
func (d *orchestratorDaemon) refreshIssueSeams(ctx context.Context) {
	if reflect.DeepEqual(d.issueSyncRead, d.issueSyncBuilt) {
		return
	}
	seams, err := d.orchestratorIssueSeams(ctx)
	if err != nil {
		fmt.Fprintf(d.warn, "orchestrator %s: the changed issue_sync is not in use yet: %s\n", safetext.Field(d.id), safetext.OneLine(err.Error()))
		return
	}
	d.tick.Issues = seams
}

// issueAppID is the GitHub App this installation recorded for one repository:
// the id the credentials service signs the call as, and the one value the sync
// holds an issue's own App to before a mirror marker counts (D2728).
//
// A repository this installation records as something other than a GitHub
// repository, or one it records no App for, is refused here rather than reached
// for: the route serves GitHub and mints as an App, so a call that named none is
// one the service could not make, and the honest answer is a line per cadence
// rather than a call the service refuses every time.
func (d *orchestratorDaemon) issueAppID(repo string) (string, error) {
	if d.env.repoProvider(repo, nil) != gitprov.KindGitHub {
		return "", fmt.Errorf("this installation records %s as no GitHub repository, and the issue route reads and opens GitHub issues alone", safetext.Field(repo))
	}
	r, ok := d.env.localRepo(repo)
	if !ok || r.GitHubAppID == "" {
		return "", fmt.Errorf("this installation records no GitHub App ID for %s, and the credentials service signs the token it reads and opens an issue with as that App", safetext.Field(repo))
	}
	return r.GitHubAppID, nil
}

// serviceIssueAdapter is one repository's credentials-service client as B4's
// seam (issuesync.Adapter): the route's shape adapted to the sync's.
//
// The two shapes are one reading of an issue and the App ID passes through
// unchanged, because the sync is what decides whose App opened an issue (D2728)
// and it can only decide that with the id the host reported.
//
// err is set where no client could be built at all — a repository this
// installation records no GitHub App for — and both acts then answer it: the
// sync writes one line per cadence and ingests nothing for that repository,
// which is the direction a repository whose reads cannot be signed fails in.
type serviceIssueAdapter struct {
	issues creds.Issues
	err    error
	// breakers hold the two calls while GitHub or the service is failing.
	breakers *orchestrator.Breakers
}

func (a serviceIssueAdapter) call(f func() error) error {
	return a.breakers.Call(func() error { return tagServiceCall(orchestrator.DepGitHub, f()) },
		orchestrator.DepCredentialsService, orchestrator.DepGitHub)
}

var _ issuesync.Adapter = serviceIssueAdapter{}

// ListOpen implements issuesync.Adapter.
func (a serviceIssueAdapter) ListOpen(ctx context.Context) ([]issuesync.Issue, error) {
	if a.err != nil {
		return nil, a.err
	}
	var list []creds.Issue
	err := a.call(func() (err error) {
		list, err = a.issues.ListOpen(ctx)
		return err
	})
	if err != nil {
		return nil, err
	}
	out := make([]issuesync.Issue, 0, len(list))
	for _, i := range list {
		out = append(out, issueOf(i))
	}
	return out, nil
}

// Open implements issuesync.Adapter.
func (a serviceIssueAdapter) Open(ctx context.Context, title, body string) (issuesync.Issue, error) {
	if a.err != nil {
		return issuesync.Issue{}, a.err
	}
	var i creds.Issue
	err := a.call(func() (err error) {
		i, err = a.issues.Open(ctx, title, body)
		return err
	})
	if err != nil {
		return issuesync.Issue{}, err
	}
	return issueOf(i), nil
}

// issueOf is one issue as the route answered it, in the sync's own shape. This
// is the only translation between the two, so they are kept one reading: the
// route's body is the host's text and the sync's is the same text, hashed on the
// way into an item and stored nowhere (D2720).
func issueOf(i creds.Issue) issuesync.Issue {
	return issuesync.Issue{
		Number: i.Number, Title: i.Title, Body: i.Body, State: i.State,
		AuthorLogin: i.AuthorLogin, AppSlug: i.AppSlug, AppID: i.AppID,
	}
}
