package runner

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/followup"
	"github.com/dimipaun/fugaro/internal/gitops"
	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/runview"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
	"github.com/dimipaun/fugaro/internal/verify"
)

// A follow-up run continues a pull request an earlier Fugaro run opened
// (design §4.4). It checks out the pull request's branch, but takes its
// configuration from the base branch; it acts on the pull request's
// comments by trusted authors, as data; and it updates the same pull
// request, never opening another. Every check at bootstrap happens before
// anything on the provider changes, so a refused follow-up leaves the pull
// request as it was.

// followState is what a follow-up carries from bootstrap to finalize.
type followState struct {
	pr       gitprov.PRInfo // the pull request as bootstrap read it
	startSHA string         // the branch's head when the run started
	// baseSHA is the commit the pull request's base branch was at, read
	// locally right after bootstrap's own fetch of it and before the agent
	// ever ran: the security escalation measures the pull request's whole
	// diff against it (security.go's securityBase), and the ref it came from
	// is a name the agent's own git could repoint at its tip, which would
	// leave that read with an empty range. Empty when that read failed.
	baseSHA  string
	wasReady bool               // the pull request was not a draft: at bootstrap, then right before finalize's push
	sel      followup.Selection // the comments the agent gets
	nonce    string             // the comments block's delimiter nonce
	restored restored           // the session to resume, or why not
	// prevOwner is the previous run's own owner_decisions block, bounded as a
	// reader may show it: the decisions the ruling this launch carries answers
	// (OD1), listed in the review briefs so a reviewer can tell a finding that
	// ruling settles from one it does not (ownerRuling).
	prevOwner *runstore.OwnerDecisions
	// prevRulings are the rulings the previous run worked from, newest first,
	// each with the decisions it answered, as that run recorded them: what this
	// one inherits when its own launch carries no ruling, and what it carries
	// behind a ruling of its own, so a question the owner has settled stays
	// settled however many rulings ago it was answered (workingRulings).
	prevRulings []runstore.OwnerRuling
	// prevAnswer is the previous follow-up's followup.md, as stored.
	prevAnswer string
	// prevAccount is the account the previous run stored, and prevAccountFile
	// which file it was: its followup.md, else its pr.md.
	prevAccount, prevAccountFile string
	// rootTask and diffStat are a fresh session's context.
	rootTask, diffStat string
	// resumedStage is the stage a resumed run enters, as the pause it picked
	// up names it (prepareResume, R18, D3185): the work stage the paused run
	// was in, and not the first one. Empty for every ordinary follow-up, which
	// starts at implement as it always has.
	resumedStage string
	// personCommits are the branch's commits no run made, as they were named
	// at the start, oldest first; personCommitsUnsure says the list may name a
	// run's own (readPersonCommits).
	personCommits       []string
	personCommitsUnsure bool
	// personFindings is what deferPersonFindings set aside, every round's.
	personFindings []Finding
	// unread is what was deferred while git could not say whose change it is
	// about: recordUnfiled asks again.
	unread []unreadFinding
	// implemented is what the implement stage left, nil when it did not end or
	// could not be read (noteImplemented).
	implemented *implementedTree
}

// followupFile is where a follow-up's agent writes its account.
const followupFile = "followup.md"

// maxAnswerRead bounds how much of the agent's followup.md is read; the
// report quotes at most a few KiB of it anyway.
const maxAnswerRead = 1 << 20

// redactor is a redactor for every secret the run knows now. It is built
// on each use: the list grows when git credentials are refreshed.
func (r *run) redactor() func(string) string { return agent.RedactFunc(r.secretList()) }

// checkoutFollowUp checks out the pull request's branch as it is on
// origin, refusing when origin no longer has it.
func (r *run) checkoutFollowUp(ctx context.Context, repo *gitops.Repo) error {
	branch := r.spec.Branch
	tip, err := repo.RemoteTip(ctx, branch)
	if err != nil {
		return fmt.Errorf("fetching %s from origin: %w", branch, err)
	}
	if tip == "" {
		return fmt.Errorf("branch %s no longer exists on origin; the PR was merged or its branch deleted", branch)
	}
	// Fetched by its full name: a tag named like the branch would win a
	// bare fetch.
	if err := repo.CheckoutNewBranch(ctx, "refs/heads/"+branch, branch); err != nil {
		return fmt.Errorf("checking out %s: %w", branch, err)
	}
	head, err := repo.HeadSHA(ctx)
	if err != nil {
		return fmt.Errorf("reading the head of %s: %w", branch, err)
	}
	r.follow.startSHA = head
	return nil
}

// projectFollowup resolves the run's follow-up trust against the project's
// published policy: for each of followup.trusted and followup.allow_public, the
// repository's own file on the base branch wins whole where it writes the key,
// and the node's value applies otherwise (R1, R5). A list the node carries is
// filtered to the run's provider (R2), so a project entry of the other
// provider's format is never trusted; a repository's explicit trusted: [] is
// written, so it wins with nobody trusted. The node is read once (projectPolicy,
// memoized and already read by admissionCheck), and a read that fails stops the
// run as every other policy read does.
func (r *run) projectFollowup(ctx context.Context, cfg *config.Config, res *config.Resolution) error {
	node, found, err := r.projectPolicy(ctx)
	if err != nil {
		return err
	}
	if !found || node == nil || node.Followup == nil {
		return nil
	}
	if res.SourceOf("followup.trusted") != config.SourceRepo && node.Followup.Trusted != nil {
		cfg.Followup.Trusted = followup.ForProvider(node.Followup.Trusted, cfg.Git.Provider)
	}
	if res.SourceOf("followup.allow_public") != config.SourceRepo && node.Followup.AllowPublic {
		cfg.Followup.AllowPublic = true
	}
	return nil
}

// readBaseConfig reads fugaro.yaml, and the files it names, from the base
// branch (origin/<ref>): a follow-up's, rather than the checked-out pull
// request branch, which an earlier agent or a comment could have changed;
// a review run's (reviewmode.go), which never trusts a reviewed pull
// request's own tree at all. The base named in it must be the task's ref.
//
// The fetch of origin/<ref> is not here but in the tree phase that precedes it
// (settleTree's checkoutTree): a tree that cannot be fetched is a tree this run
// does not work on, and reading it here would make a broken checkout look like a
// configuration this run cannot use.
//
// The ref is read in release A's naming mode whatever it is (XB2, R2): a
// follow-up's base and a review's are refs like any other, so a file that still
// writes a lifted key resolves without it and the run names the key in its log
// (config.Resolve, noteLifted). Release B's refusal is the default branch's
// alone — a repository fixes its file there and in-flight pull requests go on —
// and it is read where the run's own configuration is not (baseRigor).
func (r *run) readBaseConfig(ctx context.Context) (*config.Config, error) {
	ref := r.spec.Ref
	rev := "origin/" + ref
	data, err := r.repo.ShowFugaroYAML(ctx, rev)
	if err != nil {
		return nil, fmt.Errorf("reading fugaro.yaml at %s: %w", rev, err)
	}
	if r.d.Project != "" {
		// Before the strict parse, so a base that names no project is
		// told so rather than reported as an invalid file.
		if err := r.projectOfFile(ref, data); err != nil {
			return nil, err
		}
	}
	cfg, err := r.resolveConfig(ctx, data)
	if err != nil {
		return nil, err
	}
	if b := cfg.Git.BaseBranch; b != ref {
		return nil, fmt.Errorf("fugaro.yaml on %s names base %s; the run's base must be the branch its configuration comes from", ref, b)
	}
	read := func(rel string) (string, error) { return r.readBaseFile(ctx, rev, rel) }
	if r.instructions, err = read(cfg.Agent.Instructions); err != nil {
		return nil, fmt.Errorf("agent.instructions: %w", err)
	}
	switch {
	case cfg.Agent.Review == "" || !strings.HasPrefix(cfg.Agent.Review, "/"):
		if cfg.Agent.Review != "" {
			if r.reviewFile, err = read(cfg.Agent.Review); err != nil {
				return nil, fmt.Errorf("agent.review: %w", err)
			}
		}
	case r.review:
		// A review run never resolves agent.review: /name the way a first
		// run or a follow-up does (Claude Code looking up
		// .claude/commands/<name>.md in the checkout itself): review
		// mode's own checkout is a reviewed pull request's, which
		// stripClaudeConfig already empties of every .claude directory —
		// and even before that strip runs, a fork's own command file
		// (frontmatter allowed-tools, a body line starting with `!`) would
		// execute before the model ever reads anything, under a headless
		// agent run with every permission prompt off. The command's text
		// is read from the base branch instead, as plain prompt text
		// (readReviewCommandFromBase), the same way a non-slash
		// agent.review file already is here.
		if r.reviewFile, err = r.readReviewCommandFromBase(ctx, rev, cfg.Agent.Review); err != nil {
			return nil, fmt.Errorf("agent.review: %w", err)
		}
	}
	return cfg, nil
}

// maxLinkHops bounds how many symbolic links readBaseFile follows.
const maxLinkHops = 8

// readBaseFile reads rel, a path fugaro.yaml names, from revision rev's
// tree as a first run would read it from its checkout: the path is
// cleaned first (./a and a//b are fine), and a symbolic link is followed
// within the tree, so CLAUDE.md -> AGENTS.md reads AGENTS.md. A path, or
// a link target, that leads outside the repository is refused. "" reads
// as "".
func (r *run) readBaseFile(ctx context.Context, rev, rel string) (string, error) {
	if rel == "" {
		return "", nil
	}
	p := path.Clean(filepath.ToSlash(rel))
	for hop := 0; ; hop++ {
		if !filepath.IsLocal(p) {
			return "", fmt.Errorf("%s leads outside the repository", rel)
		}
		mode, err := r.repo.TreeEntryMode(ctx, rev, p)
		if err != nil {
			return "", err
		}
		data, err := r.repo.ShowFile(ctx, rev, p)
		if err != nil {
			return "", err
		}
		if mode != "120000" {
			return string(data), nil
		}
		if hop == maxLinkHops {
			return "", fmt.Errorf("%s: too many symbolic links", rel)
		}
		target := string(data)
		if path.IsAbs(target) {
			return "", fmt.Errorf("%s is a symbolic link outside the repository", rel)
		}
		p = path.Clean(path.Join(path.Dir(p), target))
	}
}

// checkPullRequest makes sure the follow-up may touch the pull request: the
// repository is private (or its base config allows public ones, or this is
// a resume, which reads no comments), and the
// pull request is open, from this branch of this repository, at the
// commit checked out. Only then are the pull request and the follow-up
// recorded, in one save.
func (r *run) checkPullRequest(ctx context.Context) error {
	n := r.spec.PR
	if n == 0 {
		// A resume of a pause that had no pull request yet: there is none to
		// check, and the first push opens it (adoptOpenedPR).
		r.rec.FollowUp = &runstore.FollowUp{PreviousRun: r.spec.PreviousRun, StartSHA: r.follow.startSHA}
		r.save(ctx)
		return nil
	}
	repoInfo, err := r.provider.Repository(ctx)
	if err != nil {
		return fmt.Errorf("reading the repository: %w", err)
	}
	if !repoInfo.Private && !r.cfg.Followup.AllowPublic && r.spec.Resumes == "" {
		return fmt.Errorf("follow-ups on a public repository need followup.allow_public in fugaro.yaml on %s or in the project config", r.spec.Ref)
	}
	pr, err := r.provider.PullRequest(ctx, n)
	if err != nil {
		return fmt.Errorf("reading PR #%d: %w", n, err)
	}
	switch {
	case pr.State != gitprov.PROpen:
		return fmt.Errorf("PR #%d is %s", n, pr.State)
	case pr.SourceBranch != r.spec.Branch:
		return fmt.Errorf("PR #%d's source branch is %s, not %s", n, pr.SourceBranch, r.spec.Branch)
	case !strings.EqualFold(pr.SourceRepo, r.spec.Repo):
		return fmt.Errorf("PR #%d comes from repository %s, not %s", n, pr.SourceRepo, r.spec.Repo)
	case !gitprov.SameCommit(pr.HeadSHA, r.follow.startSHA):
		return fmt.Errorf("PR #%d's head moved during bootstrap; launch again", n)
	}
	r.follow.pr, r.follow.wasReady = pr, !pr.Draft
	r.rec.PR = &runstore.PRRef{Number: n, URL: pr.URL}
	r.rec.FollowUp = &runstore.FollowUp{PR: n, PreviousRun: r.spec.PreviousRun, StartSHA: r.follow.startSHA}
	r.save(ctx)
	r.noteRegistryPRURL(pr.URL)
	return nil
}

// inheritRulings reads what the run this one continues leaves it (OD1): the
// decisions that run left waiting for the owner, and the rulings that run
// worked from, each with the decisions it answered. A follow-up reads them off
// the run before it (prepareFollowUp), and a resumed run reads them off the
// paused run's record (prepareResume) — the same pair either way, because what
// a run works from is not what suspending ends: a run launched with
// `--owner-ruled` that paused mid-stage has an answer the owner has given, and
// a resumed run whose reviewers were told nothing would mark the same finding
// needs_owner again and stop on a question already settled. What it sets is
// what workingRulings hands the briefs and what recordRuling writes onto the
// resumed run's own record, so the chain keeps the rulings past this run too.
func (r *run) inheritRulings(prevRec *runstore.Record, prevID string) {
	// What that run left the repository's owner, bounded as the launcher
	// bounded it before it accepted the ruling this launch carries: the review
	// briefs list these beside the ruling (ownerRuling).
	r.follow.prevOwner = prevRec.OwnerDecisions.Bounded()
	// And the rulings that run itself worked from, each with the decisions it
	// answered: this run inherits them when its own launch carries no ruling,
	// and carries them behind its own otherwise, so a question the owner has
	// already settled is not raised and halted on again however many rulings
	// ago it was answered (workingRulings). The record's own pair comes first,
	// then the pairs it held behind it, and the whole chain is bounded and
	// validated again on read (runstore.BoundedRulings): a record is an object
	// the job's service account writes, so text a brief cannot carry — a
	// control character, a length no task may state — is no ruling at all, and
	// a ruling with nothing to answer, or answers no ruling settles, is dropped
	// the way it is everywhere else. What is dropped is logged: the chain is
	// what keeps an answered question answered, and losing an entry to a
	// hand-edited record is worth a line in the run's log.
	chain := make([]runstore.OwnerRuling, 0, 1+len(prevRec.OwnerRuledEarlier))
	if prevRec.OwnerRuled != "" {
		chain = append(chain, runstore.OwnerRuling{Ruling: prevRec.OwnerRuled, Decisions: prevRec.OwnerRuledDecisions})
	}
	chain = append(chain, prevRec.OwnerRuledEarlier...)
	r.follow.prevRulings = runstore.BoundedRulings(chain)
	if n := len(chain) - len(r.follow.prevRulings); n > 0 {
		r.d.Log.Warn("the record of the run before this one holds rulings this run does not inherit: no brief may hold them, or the chain is longer than a record carries; this run works from the rest",
			"previous_run", prevID, "dropped", n, "of", len(chain))
	}
}

// prepareFollowUp reads the pull request's comments, refuses a stale
// follow-up, selects what the agent gets, stores comments.json, and puts
// the previous run's session in place. It runs after agent.BuildEnv, so
// every secret is registered before any comment is redacted.
func (r *run) prepareFollowUp(ctx context.Context) error {
	n, prevID := r.spec.PR, r.spec.PreviousRun
	prev := r.d.Store.Sibling(prevID)
	prevRec, err := prev.ReadRecord(ctx)
	if err != nil {
		r.d.Log.Warn("reading the previous run's record failed", "previous_run", prevID, "err", r.redact(err.Error()))
		return fmt.Errorf("previous run %s has no readable record", prevID)
	}
	r.inheritRulings(prevRec, prevID)
	prevTask, err := prev.ReadTask(ctx)
	if err != nil {
		prevTask = nil
	}
	fetched := r.d.Now().UTC()
	all, err := r.provider.Comments(ctx, n)
	if err != nil {
		return fmt.Errorf("reading PR #%d's comments: %w", n, err)
	}
	if err := r.checkStale(ctx, all, prevRec); err != nil {
		return err
	}
	if err := r.readPersonCommits(ctx, prevRec); err != nil {
		return err
	}
	since := r.since(ctx, prev, prevTask, prevRec)
	if r.follow.pr.AuthorID == "" {
		r.d.Log.Warn("the provider did not name the pull request's author, so no comment can be told apart from Fugaro's own; trusting none")
	}
	who, err := r.askWhoCounts(ctx, all, since)
	if err != nil {
		return err
	}
	redact := r.redactor()
	sel := followup.Select(all, since, who.trust, followup.DefaultLimits, redact)
	if sel.MarkersFromAnyone {
		r.d.Log.Warn("the provider could not tell Fugaro's own comments apart; honouring Fugaro markers from every author")
	}
	r.follow.sel, r.follow.nonce = sel, followup.NewNonce()
	r.d.Log.Info("pull request comments selected", "comments", len(sel.Comments), "omitted", sel.Omitted,
		"authors", len(sel.Authors), "untrusted_authors", sel.UntrustedAuthorCount, "since", since)
	snap := followup.NewSnapshot(n, sel, fetched)
	snap.TrustNotes = who.notes
	if data, err := json.MarshalIndent(snap, "", "  "); err != nil {
		r.d.Log.Warn("encoding comments.json failed", "err", err)
	} else if err := r.d.Store.PutFile(ctx, "comments.json", data, "application/json"); err != nil {
		r.d.Log.Warn("storing comments.json failed", "err", r.redact(err.Error()))
	}
	r.readPrevAccount(ctx, prev)
	if r.follow.prevAccountFile == followupFile {
		r.follow.prevAnswer = r.follow.prevAccount
	}
	fu := r.rec.FollowUp
	fu.Comments, fu.Authors, fu.UntrustedAuthors, fu.Omitted = len(sel.Comments), sel.Authors, sel.UntrustedAuthors, sel.Omitted
	fu.AuthorReasons, fu.UntrustedAuthorCount = sel.AuthorReasons, sel.UntrustedAuthorCount
	fu.AuthorLinks, fu.TrustNotes = r.authorLinks(ctx, sel, who), who.notes

	r.follow.restored = r.restoreSession(ctx, prev, r.follow.startSHA)
	if r.follow.restored.Resumed {
		fu.Session = "resumed"
	} else {
		fu.Session = "fresh"
		r.freshContext(ctx)
	}
	fu.SessionNote = r.follow.restored.Note
	r.save(ctx)
	return nil
}

// checkStale refuses a follow-up that another run overtook: Fugaro's own
// comments name the runs that posted them, and none may name a run, other
// than the previous one and this one, that pushed to the pull request and
// started after the previous one. A run that pushed nothing (its push was
// refused) never updated the pull request, so its note can't make a
// follow-up stale; nor can a run whose record can't be read.
func (r *run) checkStale(ctx context.Context, all []gitprov.Comment, prevRec *runstore.Record) error {
	for _, id := range followup.FugaroRuns(all) {
		if id == r.spec.PreviousRun || id == r.spec.RunID {
			continue
		}
		other := r.d.Store.Sibling(id)
		rec, err := other.ReadRecord(ctx)
		if err != nil {
			r.d.Log.Warn("a run named on the pull request has no readable record; not counting it", "run", id, "err", r.redact(err.Error()))
			continue
		}
		t, err := other.ReadTask(ctx)
		if err != nil {
			t = nil
		}
		if _, pushed := runview.Pushed(t, rec); pushed && rec.StartedAt.After(prevRec.StartedAt) {
			return fmt.Errorf("run %s updated PR #%d after this follow-up was launched; start a new follow-up", id, r.spec.PR)
		}
	}
	return nil
}

// since is when the comments this follow-up hasn't seen start: when the
// previous run was a follow-up, the moment it fetched its comments (so
// comments posted while it ran aren't lost); otherwise, or when that
// can't be read, the previous run's start (its pull request didn't exist
// before its finalize).
func (r *run) since(ctx context.Context, prev *runstore.Store, prevTask *task.Spec, prevRec *runstore.Record) time.Time {
	if prevRec.FollowUp == nil && (prevTask == nil || !prevTask.IsFollowUp()) {
		return prevRec.StartedAt
	}
	data, err := prev.ReadFile(ctx, "comments.json")
	var snap followup.Snapshot
	if err == nil {
		err = json.Unmarshal(data, &snap)
	}
	if err == nil && snap.Fetched.IsZero() {
		err = errors.New("it has no fetched_at")
	}
	if err != nil {
		r.d.Log.Warn("the previous follow-up's comments.json is unusable; reading comments since it started", "err", r.redact(err.Error()))
		return prevRec.StartedAt
	}
	// The fetch time is the runner's clock, comment times the provider's:
	// a margin keeps a comment posted around the fetch from being lost to
	// skew. Seeing one again is harmless; the previous answer says what
	// was already done.
	return snap.Fetched.Add(-sinceSkewMargin)
}

// sinceSkewMargin is how far before the previous follow-up's fetch the
// comments a follow-up reads start.
const sinceSkewMargin = 2 * time.Minute

// freshContext gathers what a fresh session's prompt carries: the root
// run's task, when it is still stored, and the branch's diff stat.
func (r *run) freshContext(ctx context.Context) {
	r.follow.rootTask = ""
	if id, ok := task.BranchRunID(r.spec.Branch); ok {
		switch t, err := r.d.Store.Sibling(id).ReadTask(ctx); {
		case errors.Is(err, runstore.ErrNotFound):
		case err != nil:
			r.d.Log.Warn("reading the root run's task failed", "run", id, "err", r.redact(err.Error()))
		default:
			r.follow.rootTask = t.PersonText()
		}
	}
	// The branch's diff against the run's own base of work — the branch the
	// pull request targets now (diffbase.go, diffBase), not the run's
	// configuration base, which is stale the moment the pull request is
	// retargeted.
	stat, err := sessionGit(ctx, r.repo, "diff", "--stat", r.reviewRev(ctx)+"...HEAD")
	if err != nil {
		r.d.Log.Warn("reading the branch's diff stat failed", "err", r.redact(err.Error()))
	}
	r.follow.diffStat = stat
}

// promptData fills the follow-up's prompts.
func (r *run) promptData() followup.PromptData {
	f := r.follow
	return followup.PromptData{
		PR: r.spec.PR, PRURL: f.pr.URL, Branch: r.rec.Branch, Base: r.diffBase(), StateDir: r.d.StateDir,
		Instructions: r.spec.Task, FromFindings: r.spec.FromFindings, Resumed: f.restored.Resumed, MovedCommits: f.restored.Moved,
		RootTask: f.rootTask, DiffStat: f.diffStat, PreviousAnswer: f.prevAnswer, Nonce: f.nonce, Redact: r.redactor(),
		// The ruling this run works from, which is the launch's own or the one
		// it inherits from the run before it (workingRulings): the implement
		// stage is told the owner's answer either way, or it would set about
		// changing what the owner settled. It is the newest one of the chain,
		// which is the answer this run's work is held to; the rulings behind it
		// answered questions this run is not asked to touch.
		OwnerRuled:    r.rulingText(),
		PersonCommits: f.personCommits,
	}
}

// fellBackFresh records that the saved session couldn't be resumed after
// all, and gathers a fresh session's context for the retry.
//
// The session is cleared, and it has to be: the stage that failed with
// ErrNoSession had already recorded the session it was asked to resume
// (noteSession takes the requested ID when the agent reports none, which is
// what a process that died before its result event does), and saveSession
// uploads it. Left behind, it would be re-uploaded at writeback — with this
// run's head and Pushed flag — if the fresh retry ends before the agent
// reports a session of its own (a refusal at the top of stageOnce, an
// exhausted budget, a cancel), and a later follow-up would resume a
// conversation that never saw this branch's commits.
func (r *run) fellBackFresh(ctx context.Context) {
	r.d.Log.Warn("the saved session could not be resumed; starting a fresh session")
	r.follow.restored = restored{Note: "the saved session could not be resumed"}
	r.freshContext(ctx)
	r.rec.FollowUp.Session, r.rec.FollowUp.SessionNote = "fresh", r.follow.restored.Note
	r.sessionID, r.reviewSession = "", ""
	r.save(ctx)
}

// answer is the agent's followup.md as the report quotes it, or "" when
// it wrote none. It is read as a regular file only, never through a
// symlink the agent could point at the runner's credentials.
func (r *run) answer() string {
	f, err := openNoFollow(filepath.Join(r.d.StateDir, followupFile))
	if err != nil {
		if !errors.Is(err, os.ErrNotExist) {
			r.d.Log.Warn("reading followup.md failed", "err", r.redact(err.Error()))
		}
		return ""
	}
	defer f.Close()
	if fi, err := f.Stat(); err != nil || !fi.Mode().IsRegular() {
		r.d.Log.Warn("followup.md is not a regular file; not quoting it")
		return ""
	}
	data, err := io.ReadAll(io.LimitReader(f, maxAnswerRead))
	if err != nil {
		r.d.Log.Warn("reading followup.md failed", "err", r.redact(err.Error()))
		return ""
	}
	return followup.QuoteAnswer(string(data), r.redactor())
}

// reportPosted reports whether Fugaro's identity already posted a report
// carrying this run's marker on pr, as when an earlier attempt of this
// execution posted its report. A listing that fails says no, with a
// warning: a second report is better than none. Only Self comments
// count, since anyone can type a marker: when the provider can't tell
// Fugaro's own comments apart, nothing matches and the report is posted,
// possibly twice.
func (r *run) reportPosted(ctx context.Context, pr gitprov.PR) bool {
	if r.follow.sel.MarkersFromAnyone {
		r.d.Log.Warn("the provider can't tell Fugaro's own comments apart; posting the report without checking for an earlier copy")
		return false
	}
	all, err := r.provider.Comments(ctx, pr.Number)
	if err != nil {
		r.d.Log.Warn("listing the pull request's comments failed; posting the report anyway", "err", r.redact(err.Error()))
		return false
	}
	for _, c := range all {
		// ReportRun, not FugaroRun: this asks whether this run already posted
		// its REPORT, and a ladder transition comment naming the run is not
		// one (E10a's transition can name a run that has posted nothing).
		if id, ok := gitprov.ReportRun(c.Body); c.Self && ok && id == r.rec.RunID {
			return true
		}
	}
	return false
}

// pushFollowUp pushes a follow-up's branch, only while its pull request is
// open and only onto the branch as this run left it. done is true when the
// run ended here without pushing (the pull request was merged or closed,
// its branch deleted, or someone else pushed to it): the record says why,
// and nothing but a short note for the last case goes on the pull request.
func (r *run) pushFollowUp(ctx context.Context, records []verify.Record) (done bool, err error) {
	n, branch := r.spec.PR, r.rec.Branch
	var pr gitprov.PRInfo
	if n > 0 {
		rctx, cancel := r.hurried(ctx, pushTime(ctx), settleTimeout)
		pr, err = r.readPRRetrying(rctx)
		cancel()
		if err != nil {
			// Never push to a pull request whose state is unknown.
			err = fmt.Errorf("reading PR #%d before the push: %w", n, err)
			return false, r.storeUnposted(ctx, err, records)
		}
		if pr.State != gitprov.PROpen {
			r.endUnchanged(ctx, fmt.Sprintf("PR #%d was %s during the run; nothing was pushed", n, pr.State), records)
			return true, nil
		}
		// What finalize changes is the state people see now, which they may
		// have changed during the run: the report's "was ready" is about it.
		r.follow.wasReady = !pr.Draft
	}
	err = r.pushFinal(ctx, r.rec.HeadSHA, func(ctx context.Context) error {
		return r.repo.PushExisting(ctx, branch, r.rec.HeadSHA, r.follow.startSHA)
	})
	if errors.Is(err, errCancelNow) {
		r.endCancelNow(ctx, records)
		return true, nil
	}
	if errors.Is(err, errUndone) {
		r.endUndone(ctx, err, records)
		return true, nil
	}
	switch rejected := r.asRefusal(err); {
	case rejected != nil:
		return true, r.endRefused(ctx, rejected, n, records)
	case err == nil:
		return false, nil
	case errors.Is(err, gitops.ErrBranchGone):
		r.endUnchanged(ctx, fmt.Sprintf("%s no longer exists on origin; nothing was pushed, and the branch was not recreated", branch), records)
		return true, nil
	case errors.Is(err, gitops.ErrForeignTip):
		reason := fmt.Sprintf("someone pushed to %s during the run; nothing was overwritten", branch)
		note := "**Fugaro:** " + reason + ". This run's changes were not pushed; start a new follow-up to build on the branch as it is now.\n" +
			gitprov.ReportMarker(r.rec.RunID) + "\n"
		if n == 0 {
			// No pull request to carry the note: the record has the reason.
		} else if cerr := r.provider.Comment(ctx, gitprov.PR{Number: n, URL: pr.URL}, note); cerr != nil {
			r.d.Log.Warn("posting the note about the refused push failed", "err", r.redact(cerr.Error()))
		}
		r.endUnchanged(ctx, reason, records)
		return true, nil
	}
	err = fmt.Errorf("pushing %s: %w", branch, err)
	return false, r.storeUnposted(ctx, err, records)
}

// noPRResume reports a resumed run whose pause had no pull request: it
// continues the branch and opens the pull request at its first push.
func (r *run) noPRResume() bool { return r.follow != nil && r.spec.PR == 0 }

// adoptOpenedPR turns a no-PR resume into a follow-up of the pull request it
// just opened, so the rest of finalize treats it like any other.
func (r *run) adoptOpenedPR(ctx context.Context, pr gitprov.PR) {
	r.spec.PR = pr.Number
	r.follow.pr.URL, r.follow.wasReady = pr.URL, !pr.Draft
	r.rec.PR = &runstore.PRRef{Number: pr.Number, URL: pr.URL}
	r.rec.FollowUp.PR = pr.Number
	r.save(ctx)
	r.noteRegistryPRURL(pr.URL)
	r.noteChangeSetMember(ctx, pr)
}

// readPRRetrying reads the follow-up's pull request, retrying a failure
// as ensurePR does: a passing provider error must not throw the run's
// work away.
func (r *run) readPRRetrying(ctx context.Context) (gitprov.PRInfo, error) {
	return retrying(ctx, r, "reading the pull request", func() (gitprov.PRInfo, error) {
		return r.provider.PullRequest(ctx, r.spec.PR)
	})
}

// retrying asks up to prAttempts times; what names the question in the log.
func retrying[T any](ctx context.Context, r *run, what string, ask func() (T, error)) (T, error) {
	delay := r.d.RetryDelay
	if delay == 0 {
		delay = 3 * time.Second
	}
	for attempt := 1; ; attempt++ {
		answer, err := ask()
		if err == nil || attempt == prAttempts {
			return answer, err
		}
		r.d.Log.Warn(what+" failed; retrying", "attempt", attempt, "err", safetext.Field(r.redact(err.Error())))
		select {
		case <-ctx.Done():
			return answer, err
		case <-time.After(delay):
		}
	}
}

// storeUnposted stores the report of a follow-up that stops with err
// before updating its pull request, as the infra_error Run then records,
// so diagnose still shows what the agent did. Nothing is posted. It returns err,
// which then says where the work it did not push is, as the report does.
func (r *run) storeUnposted(ctx context.Context, err error, records []verify.Record) error {
	err = r.saveUnpushed(ctx, err)
	// The save may have used up finalize's time.
	ctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), recordWriteTimeout)
	defer cancel()
	// Rule 5's last read, at this ending as at every other: a message written
	// after the last poll is recorded here rather than lost, and the report
	// below is written after it (F18, D2944).
	r.finalReadMessages(context.WithoutCancel(ctx))
	// The copy carries the class the ending itself is written with, read off
	// the error the same way Run's fallback reads it (endClassOf): a stored
	// report that named a different family from the record beside it would be
	// two readings of one run's cause.
	rec := reportCopy(r.rec, runstore.StatusInfraError, runstore.OutcomeNone, endClassOf(err), r.redact(err.Error()))
	fu := r.followUpSection()
	report := agent.Redact(reportWithMessages(&rec, r.d.Store.Prefix(), r.logTail(false, records), fu, nil,
		r.reportMessages(r.prNumber())), r.secretList())
	r.storeReport(ctx, report, fu)
	return err
}

// giveUpNoteAllowed reports whether finalize may post its not-ready note
// after EnsurePR gave up. A first run's pull request is its own; a
// follow-up's is read again first, and the note goes only on an open one:
// a transport error can hide that it was merged or closed meanwhile.
func (r *run) giveUpNoteAllowed(ctx context.Context) bool {
	n := r.spec.PR
	if r.follow == nil {
		if r.prNumber() == 0 {
			return true
		}
		n = r.prNumber() // opened early: a person may have closed it since
	}
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), giveUpCommentTimeout)
	defer cancel()
	pr, err := r.provider.PullRequest(cctx, n)
	switch {
	case err != nil:
		r.d.Log.Warn("reading the pull request before the not-ready note failed; not posting it", "err", r.redact(err.Error()))
		return false
	case pr.State != gitprov.PROpen:
		r.d.Log.Warn("the pull request is no longer open; not posting the not-ready note", "state", string(pr.State))
		return false
	}
	return true
}

// endUnchanged ends a follow-up whose pull request this run no longer
// updates: failed, with outcome none. Its report is stored, not posted,
// so diagnose still shows what the run did.
func (r *run) endUnchanged(ctx context.Context, reason string, records []verify.Record) {
	// Every reason this is called with is the pull request or the branch
	// changing under the run, which is the class branch_moved names; the two
	// branches below are the ways that fact is recorded instead.
	r.recordEnd(runstore.StatusFailed, runstore.OutcomeNone, failure.BranchMoved, reason)
	if r.follow == nil && r.isCancelled() {
		// A cancelled run stays cancelled (design 4.2a, E10); the PR note
		// is its reason.
		r.recordEnd(runstore.StatusCancelled, r.rec.Outcome, failure.Cancelled, "cancelled; "+reason)
	}
	if h := r.haltValue(); h != nil {
		// A halt stays a halt: the run stopped for its limit, and the
		// pull request was left as it was for the reason given too.
		r.rec.Halt = h
		r.recordEnd(runstore.StatusHalted, r.rec.Outcome, haltClass(h.Reason), (&HaltError{*h}).Error()+"; "+reason)
	}
	r.d.Log.Warn("the pull request was not updated", "reason", reason)
	r.storeEnded(ctx, records)
}

// storeEnded stores the report of a run that ends without posting it.
func (r *run) storeEnded(ctx context.Context, records []verify.Record) {
	// Rule 5's last read, for the endings that do not reach finalize — a
	// halt, a cancel, an infra error, a pull request that moved under the run
	// — so a message written since the last poll is recorded pending rather
	// than lost (F18, D2944). finalize does its own for the endings that do.
	r.finalReadMessages(context.WithoutCancel(ctx))
	r.settleEarlyPublish(ctx, "")
	r.updateCost()
	var fu *FollowUpSection
	if r.follow != nil {
		fu = r.followUpSection()
	}
	report := agent.Redact(reportWithMessages(r.rec, r.d.Store.Prefix(), r.logTail(false, records), fu, nil,
		r.reportMessages(r.prNumber())), r.secretList())
	r.storeReport(ctx, report, fu)
}

// followUpSection is the report's follow-up section, as far as the run
// got.
func (r *run) followUpSection() *FollowUpSection {
	f, sel := r.follow, r.follow.sel
	fu := &FollowUpSection{
		PreviousRun: r.spec.PreviousRun, Authors: sel.Authors, AuthorReasons: sel.AuthorReasons, UntrustedAuthors: sel.UntrustedAuthors,
		UntrustedAuthorCount: sel.UntrustedAuthorCount, UntrustedComments: sel.Omitted[followup.OmitUntrusted],
		MarkersFromAnyone: sel.MarkersFromAnyone, AuthorUnknown: f.pr.AuthorID == "", NoNewCommits: r.rec.HeadSHA == f.startSHA, Answer: r.answer(),
		HandBack: r.handBackPart(),
	}
	if rf := r.rec.FollowUp; rf != nil {
		fu.Session, fu.SessionNote, fu.TrustNotes = rf.Session, rf.SessionNote, rf.TrustNotes
	}
	return fu
}
