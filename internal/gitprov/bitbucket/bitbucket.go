// Package bitbucket implements gitprov.Provider against the Bitbucket Cloud
// REST API (2.0), authenticated with a Bitbucket access token -- a repository,
// workspace or project one (design §6.1).
package bitbucket

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/gitprov/httpjson"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// DefaultBaseURL is the Bitbucket Cloud API root.
const DefaultBaseURL = "https://api.bitbucket.org/2.0"

// GitUsername is the HTTPS username git uses with a repository access
// token; Cloud Build image builds use it too.
const GitUsername = "x-token-auth"

// apiMinValid is how long a token used for an API call must stay valid.
const apiMinValid = 2 * time.Minute

// Options configure a Provider.
type Options struct {
	Workspace string // the repository's workspace
	Slug      string // the repository slug
	Token     string // Bitbucket access token: Repositories read/write, Pull requests read/write
	// TokenSource is where this provider's access tokens come from, for a
	// caller that does not hold one: a token minted for a read, or from a
	// consumer the credentials service keeps. It wins over Token when both
	// are set -- a provider told its tokens are minted elsewhere must not
	// fall back to a token that was also passed -- and when it is nil the
	// static Token is wrapped into a source of its own.
	TokenSource gitprov.TokenSource
	// Proxied opens a provider that holds no Bitbucket credential at all
	// (B1.7, G1): its caller is a proxied repository's run, whose job mounts
	// no token, and every request it makes is sent to the runner's loopback
	// forwarder (Options.HTTP carries the transport that does it) where the
	// credentials service puts one on the wire. Token and TokenSource are
	// then not read, and neither is the Authorization header built: a run
	// that held one would be the credential G1 says it has none of.
	Proxied bool
	BaseURL string // API root; empty means DefaultBaseURL
	HTTP    *http.Client
	// Warn, when set, receives adapter warnings meant for the run's log:
	// once, the first time a PRSpec with non-empty Labels is seen
	// (Bitbucket Cloud pull requests have no labels, so they are silently
	// dropped otherwise), and once if the token may not read its own
	// identity (GET /user): OwnIdentities does not silence that one, because
	// the set says which accounts are Fugaro's, never that this run can tell
	// its own comments apart. Nil means no-op.
	Warn func(string)
	// OwnIdentities are the account UUIDs Fugaro's own Bitbucket tokens
	// have, as the project's node lists them (T13, F20). The credentials
	// service may serve one run with several of those tokens in turn
	// (D2355), so the run's comments are written as more than one account
	// and "Fugaro's own" is this set rather than the single account
	// GET /user answers. Empty is a node without the key, and leaves this
	// provider reading its identity exactly as it did before.
	OwnIdentities projectpolicy.BitbucketTokenIdentities
	// OwnIdentitiesPartial says OwnIdentities is missing an account this run
	// may write as: the node holds a token whose identity it could not read,
	// such as a repository access token's (R14). The credentials service
	// picks the token per request (D2355): the read GET /user answers and
	// the write that posts a comment can be served by different tokens, and
	// a throttled or broken narrower token falls back to a wider one (R12).
	// GET /user naming one of Fugaro's accounts then no longer means this run
	// can tell its own comments apart, so that Comments reports every comment
	// SelfKnown false and the run keeps honouring markers from every author.
	// False -- a node naming every token it may serve -- leaves that answer
	// standing.
	OwnIdentitiesPartial bool
}

// Provider is a Bitbucket Cloud repository.
type Provider struct {
	o        Options
	api      *httpjson.Client
	tokens   gitprov.TokenSource
	warnOnce sync.Once

	identityMu   sync.Mutex
	identityDone bool   // GET /user has given its answer
	selfUUID     string // the token's user's uuid; "" when GET /user was refused
	person       bool   // calls go through the person proxy, which refuses GET /user
}

// staticToken is a gitprov.TokenSource over one token that does not expire: a
// Bitbucket access token is one, so a caller that passes Options.Token keeps
// exactly the behaviour it had before a source existed here -- no expiry, no
// mint -- and the provider needs no second path for it.
type staticToken string

func (t staticToken) Token(context.Context, time.Duration) (string, time.Time, error) {
	return string(t), time.Time{}, nil
}

// New returns a Provider for o.
func New(o Options) (*Provider, error) {
	if o.Workspace == "" || o.Slug == "" {
		return nil, errors.New("bitbucket: workspace and repository slug are required")
	}
	tokens := o.TokenSource
	if tokens == nil && !o.Proxied {
		if o.Token == "" {
			return nil, errors.New("bitbucket: a Bitbucket access token or a token source is required")
		}
		tokens = staticToken(o.Token)
	}
	if o.BaseURL == "" {
		o.BaseURL = DefaultBaseURL
	}
	if o.Warn == nil {
		o.Warn = func(string) {}
	}
	p := &Provider{o: o, tokens: tokens}
	p.api = &httpjson.Client{
		BaseURL: o.BaseURL, HTTP: o.HTTP,
		Header: http.Header{"Accept": {"application/json"}},
	}
	if !o.Proxied {
		p.api.Auth = func(ctx context.Context) (string, error) {
			tok, _, err := p.tokens.Token(ctx, apiMinValid)
			if err != nil {
				return "", err
			}
			return "Bearer " + tok, nil
		}
	}
	return p, nil
}

type pullRequest struct {
	ID        int    `json:"id"`
	Title     string `json:"title"`
	Draft     bool   `json:"draft"`
	CreatedOn string `json:"created_on"`
	// Description is the PR's body, as Bitbucket spells it.
	Description string `json:"description"`
	Reviewers   []struct {
		UUID      string `json:"uuid"`
		AccountID string `json:"account_id"`
	} `json:"reviewers"`
	Links struct {
		HTML struct {
			Href string `json:"href"`
		} `json:"html"`
	} `json:"links"`
}

type endpoint struct {
	Branch struct {
		Name string `json:"name"`
	} `json:"branch"`
}

func branch(name string) endpoint {
	var e endpoint
	e.Branch.Name = name
	return e
}

func (p *Provider) prPath(suffix string) string {
	return "/repositories/" + url.PathEscape(p.o.Workspace) + "/" + url.PathEscape(p.o.Slug) + "/pullrequests" + suffix
}

// EnsurePR implements gitprov.Provider. Bitbucket Cloud pull requests have
// no labels, so spec.Labels is ignored (logged once per Provider instance).
// A draft is created without reviewers (see PRSpec). spec.Reviewers are account UUIDs ("{…}") or account IDs.
func (p *Provider) EnsurePR(ctx context.Context, spec gitprov.PRSpec) (gitprov.PR, error) {
	if spec.Number != 0 {
		// An update by number must never fall through to find-or-create.
		return p.updateByNumber(ctx, spec)
	}
	existing, err := p.find(ctx, spec.Branch)
	if err != nil {
		return gitprov.PR{}, err
	}
	if existing != nil {
		return p.update(ctx, *existing, spec.Draft)
	}
	if spec.Draft {
		// A draft carries no reviewers and no labels: ApplyReady adds
		// them once the PR is ready.
		spec.Reviewers, spec.Labels = nil, nil
	}
	p.warnLabels(spec.Labels)
	return p.create(ctx, spec)
}

// warnLabels says once that labels, which Bitbucket Cloud lacks, are dropped.
func (p *Provider) warnLabels(labels []string) {
	if len(labels) > 0 {
		p.warnOnce.Do(func() {
			p.o.Warn(fmt.Sprintf("bitbucket: pull request labels aren't supported; ignoring labels %v", labels))
		})
	}
}

// update puts an existing pull request (one an earlier attempt or the
// agent opened) in the wanted draft state, leaving its title and
// description alone apart from the fallback "[DRAFT] " prefix. A pull
// request already a draft either way (Bitbucket's draft flag, or the
// prefix) is left as is when a draft is wanted: stripping the prefix only
// to re-add it could leave it looking ready if the second request failed.
//
// A failed PUT returns the pull request as currently seen. When ready was
// wanted it is still a draft, the conservative direction, so the failure
// is a *gitprov.PartialError; when a draft was wanted it still looks
// ready, so the failure is a plain error the runner retries.
func (p *Provider) update(ctx context.Context, existing pullRequest, draft bool) (gitprov.PR, error) {
	seenDraft := existing.isDraft()
	title := existing.Title
	if !draft {
		title = gitprov.DraftTitle(existing.Title, false)
	}
	if seenDraft == draft && title == existing.Title {
		// Nothing would change: skip the PUT.
		return gitprov.PR{Number: existing.ID, URL: existing.Links.HTML.Href, Draft: seenDraft}, nil
	}
	var pr pullRequest
	body := map[string]any{"title": title, "draft": draft}
	if err := p.api.Do(ctx, "PUT", p.prPath(fmt.Sprintf("/%d", existing.ID)), body, &pr); err != nil {
		out := gitprov.PR{Number: existing.ID, URL: existing.Links.HTML.Href, Draft: seenDraft}
		wrapped := fmt.Errorf("updating pull request #%d: %w", existing.ID, err)
		if !draft && seenDraft {
			return out, &gitprov.PartialError{Err: wrapped}
		}
		return out, wrapped
	}
	return p.finish(ctx, pr, draft)
}

func (p *Provider) find(ctx context.Context, branch string) (*pullRequest, error) {
	q := url.Values{"q": {fmt.Sprintf(`source.branch.name="%s" AND source.repository.full_name="%s/%s" AND state="OPEN"`,
		// Bitbucket stores workspace and repository slugs in lowercase,
		// and full_name is compared as a string.
		escapeBBQL(branch), escapeBBQL(strings.ToLower(p.o.Workspace)), escapeBBQL(strings.ToLower(p.o.Slug)))}}
	var page struct {
		Values []pullRequest `json:"values"`
	}
	if err := p.api.Do(ctx, "GET", p.prPath("?"+q.Encode()), nil, &page); err != nil {
		return nil, fmt.Errorf("finding the pull request for %s: %w", branch, err)
	}
	if len(page.Values) == 0 {
		return nil, nil
	}
	return &page.Values[0], nil
}

// FindPR answers the open pull request whose source branch is branch, and
// whether one exists. gitprov.Provider has no such read — EnsurePR finds one
// only to update it — and a caller that must open a pull request only when none
// is open needs the answer BEFORE it pushes a branch (a second `fugaro project
// repos add` of a repository whose starter pull request is still open).
func (p *Provider) FindPR(ctx context.Context, branch string) (gitprov.PR, bool, error) {
	pr, err := p.find(ctx, branch)
	if err != nil || pr == nil {
		return gitprov.PR{}, false, err
	}
	return gitprov.PR{Number: pr.ID, URL: pr.Links.HTML.Href, Draft: pr.isDraft()}, true, nil
}

// escapeBBQL escapes s for embedding in a double-quoted BBQL string literal
// (Bitbucket's query language, used by find's ?q= parameter): backslashes
// and double quotes in a branch name must not be allowed to break out of
// the literal or, worse, splice extra query clauses in.
func escapeBBQL(s string) string {
	s = strings.ReplaceAll(s, `\`, `\\`)
	return strings.ReplaceAll(s, `"`, `\"`)
}

func (p *Provider) create(ctx context.Context, spec gitprov.PRSpec) (gitprov.PR, error) {
	body := map[string]any{
		"title": spec.Title, "description": spec.Body,
		"source": branch(spec.Branch), "destination": branch(spec.Base),
		"draft": spec.Draft, "close_source_branch": true,
	}
	if len(spec.Reviewers) > 0 {
		body["reviewers"] = reviewers(spec.Reviewers)
	}
	var pr pullRequest
	err := p.api.Do(ctx, "POST", p.prPath(""), body, &pr)
	var rejected error
	var se *httpjson.StatusError
	if err != nil && len(spec.Reviewers) > 0 && errors.As(err, &se) && se.Status == http.StatusBadRequest {
		// Bitbucket rejects the whole pull request over one bad reviewer
		// (an unknown account, or the token's own). That must not cost the
		// run its pull request: open it without reviewers instead.
		rejected = fmt.Errorf("reviewers %s were rejected: %w", strings.Join(spec.Reviewers, ", "), err)
		delete(body, "reviewers")
		err = p.api.Do(ctx, "POST", p.prPath(""), body, &pr)
	}
	if err != nil {
		return gitprov.PR{}, fmt.Errorf("creating the pull request for %s: %w", spec.Branch, err)
	}
	out, ferr := p.finish(ctx, pr, spec.Draft)
	return out, joinRejected(rejected, ferr)
}

// joinRejected reports rejected (a reviewer-fallback failure from create)
// alongside err (whatever finish returned), so that neither is silently
// dropped. The pull request was created either way, so a non-nil result is
// always a *gitprov.PartialError.
func joinRejected(rejected, err error) error {
	if rejected == nil {
		return err
	}
	if err == nil {
		return &gitprov.PartialError{Err: rejected}
	}
	var pe *gitprov.PartialError
	if errors.As(err, &pe) {
		return &gitprov.PartialError{Err: fmt.Errorf("%w; %s", pe.Err, rejected)}
	}
	return fmt.Errorf("%w (also, %s)", err, rejected)
}

func reviewers(ids []string) []map[string]string {
	out := make([]map[string]string, len(ids))
	for i, id := range ids {
		if strings.HasPrefix(id, "{") {
			out[i] = map[string]string{"uuid": id}
		} else {
			out[i] = map[string]string{"account_id": id}
		}
	}
	return out
}

// finish returns pr as a gitprov.PR in the wanted draft state. If
// Bitbucket did not make it a real draft, the draft is marked in the title
// instead (design §15); a title prefix left from that is removed once the
// pull request is ready. If a ready pull request is wanted but Bitbucket
// still reports it as a draft (e.g. it does not honor the draft field and
// this is the first time the run has asked it to go ready), the pull
// request is still returned — it exists and its URL and number are valid —
// alongside a *gitprov.PartialError, matching the Provider contract that an
// existing pull request is always returned even when some setting could
// not be applied.
//
// A failure to apply the title's "[DRAFT] " prefix is split by direction
// (design §4.2): a PR left looking more like a draft than requested is
// safe, since a retry heals it (EnsurePR finds the PR and re-runs finish),
// so adding the prefix that fails is reported as a plain, retryable error.
// A PR left looking more ready than requested is not safe to leave for a
// retry — the runner must not treat it as done — so removing the prefix
// that fails stays a *gitprov.PartialError, the conservative direction.
func (p *Provider) finish(ctx context.Context, pr pullRequest, draft bool) (gitprov.PR, error) {
	if !draft && pr.Draft {
		out := gitprov.PR{Number: pr.ID, URL: pr.Links.HTML.Href, Draft: true}
		return out, &gitprov.PartialError{Err: fmt.Errorf(
			"could not mark it ready: pull request #%d is still a draft after asking Bitbucket to mark it ready", pr.ID)}
	}
	addPrefix := draft && !pr.Draft
	if title := gitprov.DraftTitle(pr.Title, addPrefix); title != pr.Title {
		// The requested draft state goes along with the title, so this
		// retitle re-asserts what was asked for rather than countermanding
		// it (or, should Bitbucket ever treat an omitted field as false,
		// clearing it).
		body := map[string]any{"title": title, "draft": draft}
		if err := p.api.Do(ctx, "PUT", p.prPath(fmt.Sprintf("/%d", pr.ID)), body, nil); err != nil {
			// The pull request still exists with its title unchanged; the
			// Provider contract (design, gitprov.go) requires it be returned
			// alongside the failure rather than dropped.
			out := gitprov.PR{Number: pr.ID, URL: pr.Links.HTML.Href, Draft: pr.Draft}
			wrapped := fmt.Errorf("retitling pull request #%d: %w", pr.ID, err)
			if addPrefix {
				// The PR still looks ready (unmarked), which a retry can
				// safely correct, so this is a plain error the runner will
				// retry EnsurePR over.
				return out, wrapped
			}
			// The prefix is still there, so the PR is still a draft.
			out.Draft = true
			return out, &gitprov.PartialError{Err: wrapped}
		}
	}
	return gitprov.PR{Number: pr.ID, URL: pr.Links.HTML.Href, Draft: draft, DraftFallback: addPrefix}, nil
}

// Comment implements gitprov.Provider.
func (p *Provider) Comment(ctx context.Context, pr gitprov.PR, body string) error {
	in := map[string]any{"content": map[string]string{"raw": body}}
	if err := p.api.Do(ctx, "POST", p.prPath(fmt.Sprintf("/%d/comments", pr.Number)), in, nil); err != nil {
		return fmt.Errorf("commenting on pull request #%d: %w", pr.Number, err)
	}
	return nil
}

// GitAuth implements gitprov.Provider. The token is this provider's source's:
// a static one is used as is (design §6.2) and comes back with no expiry,
// because it does not expire during a run, and a minted one comes back with
// the life its mint gave it, so a caller knows when to ask again.
func (p *Provider) GitAuth(ctx context.Context, minValid time.Duration) (gitprov.GitAuth, error) {
	if p.o.Proxied {
		// A proxied provider mints nothing and hands git nothing: the job
		// holds no Bitbucket credential (G1), and the request git makes
		// through the forwarder is authenticated by the credentials service
		// on the wire, not by a credential in this environment. An empty
		// Token is what "git needs no credentials" is spelled with
		// (gitprov.GitAuth).
		return gitprov.GitAuth{}, nil
	}
	tok, expires, err := p.tokens.Token(ctx, minValid)
	if err != nil {
		return gitprov.GitAuth{}, err
	}
	return gitprov.GitAuth{Username: GitUsername, Token: tok, Expires: expires}, nil
}

// Repository implements gitprov.Provider. The reply names the repository's
// default branch as well — the mainbranch field defaultBranch reads and
// refuses a read without — so it is carried out of this read rather than
// fetched by a call of its own. Nothing here refuses a repository that names
// none: only a read that needs the name can judge that, as defaultBranch does.
func (p *Provider) Repository(ctx context.Context) (gitprov.RepoInfo, error) {
	var repo struct {
		IsPrivate  *bool `json:"is_private"`
		MainBranch *struct {
			Name string `json:"name"`
		} `json:"mainbranch"`
	}
	path := "/repositories/" + url.PathEscape(p.o.Workspace) + "/" + url.PathEscape(p.o.Slug)
	if err := p.api.Do(ctx, "GET", path, nil, &repo); err != nil {
		return gitprov.RepoInfo{}, fmt.Errorf("reading the repository: %w", err)
	}
	if repo.IsPrivate == nil {
		// Never guess: a public repository taken for private would let a
		// follow-up run there without allow_public.
		return gitprov.RepoInfo{}, errors.New("reading the repository: the response has no is_private field")
	}
	info := gitprov.RepoInfo{Private: *repo.IsPrivate}
	if repo.MainBranch != nil {
		info.DefaultBranch = repo.MainBranch.Name
	}
	return info, nil
}

// pullDetail is GET …/pullrequests/{id}.
type pullDetail struct {
	pullRequest
	State  string `json:"state"`  // OPEN, MERGED, DECLINED or SUPERSEDED
	Author *user  `json:"author"` // author.account_id is <digits>:<uuid>
	// Participants are the reviewers and everyone else who took part.
	Participants []struct {
		State string `json:"state"` // approved, changes_requested or null
	} `json:"participants"`
	Source struct {
		Branch struct {
			Name string `json:"name"`
		} `json:"branch"`
		Commit *struct {
			Hash string `json:"hash"` // abbreviated, 12 hex
		} `json:"commit"`
		Repository *struct {
			FullName string `json:"full_name"`
		} `json:"repository"`
	} `json:"source"`
	// Destination is the pull request's base branch *now* (PRInfo.Base):
	// Bitbucket reports the branch a pull request targets on the same
	// response, which is what a run must read rather than assume.
	Destination struct {
		Branch struct {
			Name string `json:"name"`
		} `json:"branch"`
	} `json:"destination"`
}

func (p *Provider) getPull(ctx context.Context, number int) (pullDetail, gitprov.PRInfo, error) {
	if number <= 0 {
		return pullDetail{}, gitprov.PRInfo{}, fmt.Errorf("reading pull request #%d: not a pull request number", number)
	}
	var d pullDetail
	if err := p.api.Do(ctx, "GET", p.prPath(fmt.Sprintf("/%d", number)), nil, &d); err != nil {
		return pullDetail{}, gitprov.PRInfo{}, fmt.Errorf("reading pull request #%d: %w", number, err)
	}
	if d.ID != number {
		// Never act on another pull request than the one asked for.
		return pullDetail{}, gitprov.PRInfo{}, fmt.Errorf("reading pull request #%d: the response is for #%d", number, d.ID)
	}
	info := gitprov.PRInfo{Number: d.ID, URL: d.Links.HTML.Href, Draft: d.isDraft(), Title: d.Title, Body: d.Description, AuthorID: d.Author.accountID(),
		SourceBranch: d.Source.Branch.Name, Base: d.Destination.Branch.Name}
	if d.Source.Commit != nil {
		info.HeadSHA = d.Source.Commit.Hash
	}
	if d.Source.Repository != nil {
		info.SourceRepo = d.Source.Repository.FullName
	}
	switch d.State {
	case "OPEN":
		info.State = gitprov.PROpen
	case "MERGED":
		info.State = gitprov.PRMerged
	case "DECLINED", "SUPERSEDED":
		info.State = gitprov.PRClosed
	default:
		return pullDetail{}, gitprov.PRInfo{}, fmt.Errorf("reading pull request #%d: unknown state %q", number, d.State)
	}
	return d, info, nil
}

// isDraft reports whether the pull request is a draft, by Bitbucket's
// flag or by the fallback title prefix (design §15).
func (pr pullRequest) isDraft() bool {
	return pr.Draft || strings.HasPrefix(pr.Title, gitprov.DraftPrefix)
}

// FetchPRHead implements gitprov.Provider (design generic-tool §3.6, G12).
// Unlike GitHub, Bitbucket keeps no base-repository ref for a pull
// request's head, so review mode's actual checkout of a fork PR is
// unverified here (docs/recipes.md §3 says so): this reads the same
// metadata PullRequest does. Fork is decided the same way a follow-up's own check
// does (followup.go, runner.checkPullRequest): the head repository's full
// name differs from this Provider's own workspace/slug, which fails closed
// (Fork: true) when Bitbucket reports no source repository at all.
// Bitbucket has no author_association, so Collaborator and Self are always
// false: review mode's trusted-author gate (reviewmode.go) does not use
// them for this provider at all, and fails closed on every fork instead
// (same-repository pull requests need no author check: pushing a branch
// here already needs write access).
//
// Bitbucket's own pull-request response gives only an abbreviated, 12-hex
// commit hash (pullDetail.Source.Commit.Hash); gitops.ValidCommitSHA (the
// check review mode runs on every PRHead.SHA before any checkout) requires
// a full, 40- or 64-character one, since git has no short-hash wire
// protocol at all (`git fetch origin <12-hex>` fails outright, "couldn't
// find remote ref"). Left unresolved, this refused every single
// Bitbucket pull request review mode ever saw, trusted same-repository
// ones included — resolveFullHash below resolves it, for an OPEN,
// same-repository head only: a fork's own commit may not even be
// reachable from this repository to resolve against, and review mode
// refuses every Bitbucket fork before checkout regardless (checkReviewAuthor),
// so there is nothing to gain by resolving one; a closed or declined pull
// request's source commit can be gone from Bitbucket entirely (its branch
// deleted on merge, say), so resolving it would 404 and surface as an
// infra error instead of checkReviewPRs' own "not open" refusal.
func (p *Provider) FetchPRHead(ctx context.Context, number int) (gitprov.PRHead, error) {
	d, info, err := p.getPull(ctx, number)
	if err != nil {
		return gitprov.PRHead{}, err
	}
	own := p.o.Workspace + "/" + p.o.Slug
	fork := !strings.EqualFold(info.SourceRepo, own)
	open := info.State == gitprov.PROpen
	sha := info.HeadSHA
	if sha != "" && !fork && open {
		// Resolved only when still open: a closed or declined pull
		// request's source branch, and the commit it pointed at, can be
		// gone from Bitbucket entirely (the branch deleted on merge, say),
		// so the commit endpoint 404s — reproduced with a fake 404 — which
		// would otherwise surface as a "reading pull request" infra error
		// instead of checkReviewPRs' own, clearer "not open" refusal.
		full, err := p.resolveFullHash(ctx, sha)
		if err != nil {
			return gitprov.PRHead{}, fmt.Errorf("pull request #%d: %w", number, err)
		}
		sha = full
	}
	return gitprov.PRHead{
		SHA: sha, Base: info.Base, Fork: fork, Open: info.State == gitprov.PROpen,
		AuthorID: info.AuthorID, AuthorLogin: d.Author.displayName(), SourceRepo: info.SourceRepo,
	}, nil
}

// resolveFullHash resolves rev (Bitbucket's pull request source.commit.hash,
// always abbreviated to 12 hex) to the full commit hash review mode's
// `git fetch`/`git worktree add` need (gitops.ValidCommitSHA refuses
// anything shorter). UNVERIFIED against the real API (no live Bitbucket
// access here): the shape — GET .../commit/{rev} returning the full hash
// in the same "hash" field the pull request's own source.commit already
// uses — follows Bitbucket's documented commit object
// (https://developer.atlassian.com/cloud/bitbucket/rest/api-group-commits/#api-repositories-workspace-repo-slug-commit-revision-get),
// not a recorded live response; the owner should verify it in the sandbox
// before relying on `review-only`/`pick` against a real Bitbucket
// repository, the same caveat the fork-checkout path above already needs.
func (p *Provider) resolveFullHash(ctx context.Context, rev string) (string, error) {
	hash, err := p.commitHash(ctx, rev)
	if err != nil {
		return "", fmt.Errorf("resolving commit %s to its full hash: %w", rev, err)
	}
	// Both checked, not only ValidCommitSHA's shape: the response is a
	// full hash for the exact commit asked for, not merely something
	// gitops.ValidCommitSHA would accept — the API answering with an
	// unrelated (if validly-shaped) commit, or even a crafted value like
	// "--upload-pack=..." that happens to pass the shape check alone,
	// must not reach `git fetch`/`git worktree add` as the revision to
	// check out.
	if !strings.HasPrefix(hash, rev) {
		return "", fmt.Errorf("resolving commit %s to its full hash: got %s, not a full hash of the same commit", rev, hash)
	}
	return hash, nil
}

// commitHash is the full hash the commit endpoint answers for one revision,
// checked to be a full commit here because every caller holds it to that shape
// (gitops.ValidCommitSHA). It is the read both the pull request's abbreviated
// hash (resolveFullHash) and a catalog source's branch (Commit) go through:
// the same endpoint, the same "hash" field, one rule about what a commit is.
func (p *Provider) commitHash(ctx context.Context, rev string) (string, error) {
	path := "/repositories/" + url.PathEscape(p.o.Workspace) + "/" + url.PathEscape(p.o.Slug) + "/commit/" + url.PathEscape(rev)
	var c struct {
		Hash string `json:"hash"`
	}
	if err := p.api.Do(ctx, "GET", path, nil, &c); err != nil {
		return "", err
	}
	if c.Hash == "" {
		return "", errors.New("no hash in the response")
	}
	if !gitops.ValidCommitSHA(c.Hash) {
		return "", fmt.Errorf("got %s, which is not a full commit", pluginwire.Printable(c.Hash))
	}
	return c.Hash, nil
}

// PullRequest implements gitprov.Provider.
func (p *Provider) PullRequest(ctx context.Context, number int) (gitprov.PRInfo, error) {
	_, info, err := p.getPull(ctx, number)
	return info, err
}

// PullRequestByBranch implements gitprov.PRBranchReader: the pull request
// opened from branch, whatever its state, so `fugaro followups` can tell a
// merged parent from an open one without trusting a number a job wrote
// (D1843, F30).
//
// It is find's query with the state clause left out, which is what makes a
// MERGED or DECLINED pull request visible here: find asks for OPEN alone,
// because its caller is about to create one. The list reply carries the
// state already, so unlike GitHub one request answers it — but the pull
// request is still read back through getPull, which is the single place
// that decides PRMerged from PRClosed and refuses a state it does not know.
func (p *Provider) PullRequestByBranch(ctx context.Context, branch string) (gitprov.PRInfo, bool, error) {
	q := url.Values{"q": {fmt.Sprintf(`source.branch.name="%s" AND source.repository.full_name="%s/%s"`,
		escapeBBQL(branch), escapeBBQL(strings.ToLower(p.o.Workspace)), escapeBBQL(strings.ToLower(p.o.Slug)))}}
	var page struct {
		Values []pullRequest `json:"values"`
	}
	if err := p.api.Do(ctx, "GET", p.prPath("?"+q.Encode()), nil, &page); err != nil {
		return gitprov.PRInfo{}, false, fmt.Errorf("finding the pull request for %s: %w", branch, err)
	}
	if len(page.Values) == 0 {
		return gitprov.PRInfo{}, false, nil
	}
	// The newest is picked here: the person proxy refuses a sort parameter.
	newest, newestAt := page.Values[0], time.Time{}
	for _, v := range page.Values {
		if at, err := time.Parse(time.RFC3339Nano, v.CreatedOn); err == nil && at.After(newestAt) {
			newest, newestAt = v, at
		}
	}
	_, info, err := p.getPull(ctx, newest.ID)
	if err != nil {
		return gitprov.PRInfo{}, false, err
	}
	return info, true, nil
}

// updateByNumber is EnsurePR for spec.Number: it reads that pull request
// and changes its draft state only when it is still open on spec.Branch.
// It never looks a pull request up by branch, and never creates one. It
// doesn't check the source repository: a pull request's source can't
// change, and the follow-up checked it when it started.
func (p *Provider) updateByNumber(ctx context.Context, spec gitprov.PRSpec) (gitprov.PR, error) {
	d, info, err := p.getPull(ctx, spec.Number)
	if err != nil {
		return gitprov.PR{}, err
	}
	pr := gitprov.PR{Number: info.Number, URL: info.URL, Draft: info.Draft}
	if info.State != gitprov.PROpen {
		return pr, fmt.Errorf("pull request #%d is %s: %w", info.Number, info.State, gitprov.ErrPRNotOpen)
	}
	if info.SourceBranch != spec.Branch {
		return pr, fmt.Errorf("pull request #%d is on %s, not %s: %w", info.Number, info.SourceBranch, spec.Branch, gitprov.ErrPRNotOpen)
	}
	return p.update(ctx, d.pullRequest, spec.Draft)
}

// putPull PUTs title, description and the real draft flag together, and
// nothing else. Bitbucket's PUT is not documented to keep omitted fields:
// the recorded exchanges show a PUT of {title, draft} keeping the
// description and the reviewers, but nothing recorded shows what a PUT
// carrying a new description does to the draft flag, so each text PUT
// re-sends all three from the pull request just read (assumption A3).
func (p *Provider) putPull(ctx context.Context, id int, extra map[string]any, cur pullRequest, title, description string) (pullRequest, error) {
	body := map[string]any{"title": title, "description": description, "draft": cur.Draft}
	for k, v := range extra {
		body[k] = v
	}
	var out pullRequest
	err := p.api.Do(ctx, "PUT", p.prPath(fmt.Sprintf("/%d", id)), body, &out)
	return out, err
}

// UpdatePR implements gitprov.Provider: one GET, then at most one text PUT
// (skipped when nothing changes), then the draft flip through update.
func (p *Provider) UpdatePR(ctx context.Context, number int, u gitprov.PRUpdate) (gitprov.PR, error) {
	d, info, err := p.getPull(ctx, number)
	if err != nil {
		return gitprov.PR{}, err
	}
	cur := d.pullRequest
	pr := gitprov.PR{Number: info.Number, URL: info.URL, Draft: info.Draft, DraftFallback: strings.HasPrefix(cur.Title, gitprov.DraftPrefix) && !cur.Draft}
	if info.State != gitprov.PROpen {
		return pr, fmt.Errorf("pull request #%d is %s: %w", info.Number, info.State, gitprov.ErrPRNotOpen)
	}
	title, desc := cur.Title, cur.Description
	if u.Title != nil {
		title = *u.Title
		if strings.HasPrefix(cur.Title, gitprov.DraftPrefix) && (u.Draft == nil || *u.Draft) {
			title = gitprov.DraftTitle(title, true)
		}
	}
	if u.Body != nil {
		desc = *u.Body
	}
	if title != cur.Title || desc != cur.Description {
		out, err := p.putPull(ctx, number, nil, cur, title, desc)
		if err != nil {
			return pr, fmt.Errorf("updating pull request #%d: %w", number, err)
		}
		if out.ID == number {
			cur = out
		} else {
			cur.Title, cur.Description = title, desc
		}
	}
	if u.Draft != nil && *u.Draft != info.Draft {
		return p.update(ctx, cur, *u.Draft)
	}
	return pr, nil
}

// ApplyReady implements gitprov.Provider: one GET, then, when a reviewer
// is not yet on the pull request, one PUT carrying the existing reviewers
// plus the new ones along with the current title, description and draft
// flag. Labels are not supported and are dropped with a warning.
func (p *Provider) ApplyReady(ctx context.Context, number int, want, labels []string) error {
	p.warnLabels(labels)
	d, info, err := p.getPull(ctx, number)
	if err != nil {
		return err
	}
	if info.State != gitprov.PROpen {
		return fmt.Errorf("pull request #%d is %s: %w", info.Number, info.State, gitprov.ErrPRNotOpen)
	}
	all := d.pullRequest.reviewerRefs()
	var added []string
	for _, id := range want {
		if !d.pullRequest.hasReviewer(id) {
			added = append(added, id)
		}
	}
	if len(added) == 0 {
		return nil
	}
	all = append(all, reviewers(added)...)
	_, err = p.putPull(ctx, number, map[string]any{"reviewers": all}, d.pullRequest, d.Title, d.Description)
	if err != nil {
		var se *httpjson.StatusError
		if errors.As(err, &se) && se.Status == http.StatusBadRequest {
			// One bad reviewer (an unknown account, or the token's own)
			// fails the whole request; the PR stays as it was, ready.
			return &gitprov.PartialError{Err: fmt.Errorf("reviewers %s were rejected: %w", strings.Join(added, ", "), err)}
		}
		return &gitprov.PartialError{Err: fmt.Errorf("requesting reviewers on pull request #%d: %w", number, err)}
	}
	return nil
}

func (pr pullRequest) reviewerRefs() []map[string]string {
	var out []map[string]string
	for _, r := range pr.Reviewers {
		switch {
		case r.UUID != "":
			out = append(out, map[string]string{"uuid": r.UUID})
		case r.AccountID != "":
			out = append(out, map[string]string{"account_id": r.AccountID})
		}
	}
	return out
}

// hasReviewer reports whether id (a "{uuid}" or an account ID) is already
// a reviewer. UUIDs compare case-insensitively.
func (pr pullRequest) hasReviewer(id string) bool {
	for _, r := range pr.Reviewers {
		if strings.EqualFold(r.UUID, id) || (r.AccountID != "" && r.AccountID == id) {
			return true
		}
	}
	return false
}
