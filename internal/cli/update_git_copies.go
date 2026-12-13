package cli

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/initflow"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/report"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
	"gopkg.in/yaml.v3"
)

// The copy of this installation's git values into the credentials service's
// bundle (G14 of docs/git-credentials-through-service, D3904): the project's
// `bitbucket-token` and `github-app-key` copies, and a Bitbucket repository's
// own token, which becomes the typed `bitbucket-token--<name>` with its
// `bitbucket_tokens` record. It follows update_keys.go: the owner's own
// session only, the value read into memory and never printed, one version of
// the bundle through the writer `creds set` uses.
//
// It runs ahead of the policy publish, as the policy stage's first act
// (gitCopyPolicyStage), because the node's `bitbucket_tokens` is derived from
// the records this writes: one update then publishes a node that serves the
// token. The bundle wins: an entry it already holds is never overwritten, and
// a copy already made is recognised by its record's coverage and its value, so
// a second update writes nothing. The Secret Manager copies are retired by retireGitCopies (G21).

// gitCopy is one value to move: the bundle key it belongs under, the container
// it is read from, and, for a repository's own token, the record that makes
// the proxy select it.
type gitCopy struct {
	key       string
	logical   string
	container string
	kind      credsvc.Kind
	repo      string
	rec       *config.BitbucketToken
	newRec    bool
	value     []byte
	release   func()
}

type gitCopyPlan struct {
	lc     *localcfg.Config
	store  *bundleStore
	before bundleDoc
	copies []*gitCopy
	// lines are the bundle-wins notes, one per value the bundle already holds
	// a different copy of.
	lines []string
}

func (p *gitCopyPlan) release() {
	for _, c := range p.copies {
		clear(c.value)
		if c.release != nil {
			c.release()
		}
	}
}

func (p *gitCopyPlan) writes() []*gitCopy {
	return slices.DeleteFunc(slices.Clone(p.copies), func(c *gitCopy) bool { return c.value == nil })
}

func (p *gitCopyPlan) owed() bool { return len(p.copies) > 0 }

func (p *gitCopyPlan) detail() string {
	return fmt.Sprintf("copy %d git value(s) into the credentials service's bundle", len(p.copies))
}

const gitCopyNoServiceReason = "the config has no credentials_service block, so there is no bundle to copy git values into"

func gitCopySessionReason() string {
	return "git values were not copied: that is a person's own update at their own terminal, not a coding agent's session or a run's: run " + selfCommand() + " update yourself"
}

func gitCopyNotOwnerReason(lc *localcfg.Config) string {
	return fmt.Sprintf("git values were not copied: a project owner of %s must run %s update", safetext.Field(lc.GCPProject), selfCommand())
}

func gitCopyUnreadable(err error) error {
	return &copySkip{reason: "git values were not copied: " + oneLineCLI(remoteErr(err, nil).Error()), undone: true}
}

// gitCopyFold folds a slug to the account-name rule (config.ClaudeAccountNameRE):
// lower-case letters and digits, a single dash between runs, a letter first.
func gitCopyFold(slug string) string {
	var b strings.Builder
	dash := false
	for _, r := range strings.ToLower(slug) {
		if r >= 'a' && r <= 'z' || r >= '0' && r <= '9' {
			if dash && b.Len() > 0 {
				b.WriteByte('-')
			}
			dash = false
			b.WriteRune(r)
			continue
		}
		dash = true
	}
	switch s := b.String(); {
	case s == "":
		return "r"
	case s[0] >= '0' && s[0] <= '9':
		return "r-" + s
	default:
		return s
	}
}

// gitCopyNames is R9's name for each repository (slugs maps a repository to its
// slug): the fold of its slug when it fits the rule and no other repository's
// fold or record name is the same, else the fold's first 24 characters, a dash
// and six hex characters of the SHA-256 of the repository. A trailing dash is
// trimmed before the hash, so the name stays legal and two repositories never
// collide.
func gitCopyNames(slugs map[string]string, taken map[string]bool) map[string]string {
	count := map[string]int{}
	for _, s := range slugs {
		count[gitCopyFold(s)]++
	}
	out := make(map[string]string, len(slugs))
	for repo, s := range slugs {
		f := gitCopyFold(s)
		if len(f) <= config.MaxClaudeAccountNameLen && count[f] == 1 && !taken[f] {
			out[repo] = f
			continue
		}
		sum := sha256.Sum256([]byte(repo))
		out[repo] = strings.TrimRight(f[:min(24, len(f))], "-") + "-" + hex.EncodeToString(sum[:])[:6]
	}
	return out
}

// gitCoverageReaches is whether a record's coverage entry names repo: the
// repository itself or its whole workspace. A project token's coverage is a
// workspace slug and a UUID, which this cannot judge, so it never reaches.
func gitCoverageReaches(rec config.BitbucketToken, repo string) bool {
	if rec.Type == config.BitbucketTokenTypeProject {
		return false
	}
	repo = strings.ToLower(repo)
	for _, c := range rec.Coverage {
		c = strings.ToLower(c)
		if c == repo {
			return true
		}
		if ws, ok := strings.CutSuffix(c, "/*"); ok && strings.HasPrefix(repo, ws+"/") {
			return true
		}
	}
	return false
}

func gitCopyRead(ctx context.Context, e *initEngine) (*gitCopyPlan, error) {
	lc := e.lc
	// The agent marker is judged by the command's own input, as the update's
	// other steps do (stdinTerminal), so a person's IDE terminal is not refused.
	if agentMarker(os.Getenv, e.r.stdinTerminal()) != "" || managedFlagRunMarker(os.Getenv) != "" || refuseHTTP2Debug(os.Getenv) != nil {
		return nil, &copySkip{reason: gitCopySessionReason(), undone: true}
	}
	if lc.CredentialsService == nil {
		return nil, &copySkip{reason: gitCopyNoServiceReason}
	}
	store, err := openBundleStore(ctx, lc)
	if err != nil {
		return nil, gitCopyUnreadable(err)
	}
	if err := store.check(ctx); err != nil {
		return nil, gitCopyUnreadable(err)
	}
	if err := bundleOwnerProbe(ctx, store, lc, "copied"); err != nil {
		return nil, &copySkip{reason: gitCopyNotOwnerReason(lc), undone: true}
	}
	before, err := providerKeyBundleBefore(ctx, store)
	if err != nil {
		return nil, gitCopyUnreadable(err)
	}
	_, root, err := bundleNodes(before.raw)
	if err != nil {
		return nil, err
	}
	p := &gitCopyPlan{lc: lc, store: store, before: before}
	slugs, taken := map[string]string{}, map[string]bool{}
	var bbRepos []string
	for _, repo := range slices.Sorted(maps.Keys(lc.Repos)) {
		if lc.Repos[repo].Provider != "bitbucket" {
			continue
		}
		slug, err := task.Slug("bitbucket", repo)
		if err != nil {
			return nil, userErr("%s: %v; nothing was copied", safetext.Field(repo), err)
		}
		slugs[repo] = slug
		bbRepos = append(bbRepos, repo)
	}
	for _, rec := range lc.BitbucketTokens {
		taken[rec.Name] = true
	}
	names := gitCopyNames(slugs, taken)

	// consider reads one container and decides what the bundle needs for it.
	// A container holding no version is nothing to copy; one this run cannot
	// read is the skip's cause.
	consider := func(c *gitCopy) error {
		value, _, found, err := copyContainerNewest(ctx, store, keyCopy{container: c.logical}, c.container)
		if err != nil {
			return err
		}
		if !found {
			return nil
		}
		if c.kind != credsvc.KindGitHubApp {
			value = bytes.TrimSpace(value)
		}
		if err := validateBundleValue(value, c.kind); err != nil {
			clear(value)
			p.lines = append(p.lines, fmt.Sprintf("%s holds a value the bundle cannot carry, so it was not copied", safetext.Field(c.container)))
			return nil
		}
		held, has := bundleNodeValue(root, c.key)
		if has {
			same := held == string(value)
			clear(value)
			if !same {
				p.lines = append(p.lines, fmt.Sprintf("the bundle already holds %s: its value wins over the copy in Secret Manager", safetext.Field(c.key)))
				return nil
			}
			if !c.newRec {
				return nil
			}
			// The entry holds this very value and its record is missing: the
			// record is all that is owed.
			c.value = nil
			p.copies = append(p.copies, c)
			return nil
		}
		e.slots()
		release, err := e.hold(value)
		if err != nil {
			clear(value)
			return err
		}
		c.value, c.release = value, release
		p.copies = append(p.copies, c)
		return nil
	}

	for _, c := range []*gitCopy{
		{key: config.BitbucketSecret, logical: config.BitbucketSecret, kind: credsvc.KindGit},
		{key: config.GitHubAppKeySecret, logical: config.GitHubAppKeySecret, kind: credsvc.KindGitHubApp},
	} {
		c.container = gcp.ProjectSecretID(lc.Name, c.logical)
		if err := consider(c); err != nil {
			p.release()
			return nil, gitCopyUnreadable(err)
		}
	}
	if err := gitCopyRepoAppKey(ctx, p, root, consider); err != nil {
		p.release()
		return nil, gitCopyUnreadable(err)
	}
	for _, repo := range bbRepos {
		c := &gitCopy{logical: config.BitbucketSecret, container: gcp.SecretID(slugs[repo], config.BitbucketSecret), kind: credsvc.KindGit, repo: repo}
		covered := false
		for i := range lc.BitbucketTokens {
			rec := lc.BitbucketTokens[i]
			if rec.Type == config.BitbucketTokenTypeRepo && len(rec.Coverage) == 1 && strings.EqualFold(rec.Coverage[0], repo) {
				c.rec, c.key = &rec, config.BitbucketTokenKey(rec.Name)
			} else if _, has := bundleNodeValue(root, config.BitbucketTokenKey(rec.Name)); has && gitCoverageReaches(rec, repo) {
				covered = true
			}
		}
		if covered && c.rec == nil {
			found, err := copyContainerHolds(ctx, store, c)
			if err != nil {
				p.release()
				return nil, gitCopyUnreadable(err)
			}
			if found {
				p.lines = append(p.lines, fmt.Sprintf("the bundle already holds a token covering %s: it wins over the copy in Secret Manager", safetext.Field(repo)))
			}
			continue
		}
		if c.rec == nil {
			c.newRec = true
			c.rec = &config.BitbucketToken{Name: names[repo], Type: config.BitbucketTokenTypeRepo, Coverage: []string{repo}}
			c.key = config.BitbucketTokenKey(names[repo])
		}
		if err := consider(c); err != nil {
			p.release()
			return nil, gitCopyUnreadable(err)
		}
	}
	if slices.ContainsFunc(p.copies, func(c *gitCopy) bool { return c.value != nil && strings.HasPrefix(c.key, config.BitbucketTokenPrefix) }) {
		req := bundleReaderRequirement(bundleEntryReader{entry: config.BitbucketTokenPrefix + "<name>", since: bitbucketTokenSince, held: true})
		if err := refuseAnEntryTheServiceCannotRead(ctx, lc, req.entry, req.since); err != nil {
			p.release()
			return nil, &copySkip{reason: "typed Bitbucket tokens were not copied: " + oneLineCLI(err.Error()), undone: true}
		}
	}
	return p, nil
}

// gitCopyIsGitHub counts a repository with no provider and a recorded App ID
// as GitHub: only a GitHub repository has one.
func gitCopyIsGitHub(r localcfg.Repo) bool {
	return r.Provider == "github" || r.Provider == "" && r.GitHubAppID != ""
}

// gitCopyRepoAppKey copies the first per-repository App key, in repository
// order, when neither the project-wide container nor the bundle holds one (the
// bundle carries a single key). The project-wide copy, if any, is already in
// p.copies.
func gitCopyRepoAppKey(ctx context.Context, p *gitCopyPlan, root *yaml.Node, consider func(*gitCopy) error) error {
	if _, has := bundleNodeValue(root, config.GitHubAppKeySecret); has || slices.ContainsFunc(p.copies, func(c *gitCopy) bool { return c.key == config.GitHubAppKeySecret }) {
		return nil
	}
	var repos []string
	for _, repo := range slices.Sorted(maps.Keys(p.lc.Repos)) {
		if gitCopyIsGitHub(p.lc.Repos[repo]) {
			repos = append(repos, repo)
		}
	}
	if len(repos) == 0 {
		return nil
	}
	container := func(repo string) (string, error) {
		slug, err := task.Slug("github", repo)
		if err != nil {
			return "", userErr("%s: %v; nothing was copied", safetext.Field(repo), err)
		}
		return gcp.SecretID(slug, config.GitHubAppKeySecret), nil
	}
	var first *gitCopy
	var from string
	for _, repo := range repos {
		id, err := container(repo)
		if err != nil {
			return err
		}
		c := &gitCopy{key: config.GitHubAppKeySecret, logical: config.GitHubAppKeySecret, container: id, kind: credsvc.KindGitHubApp}
		if err := consider(c); err != nil {
			return err
		}
		if len(p.copies) > 0 && p.copies[len(p.copies)-1] == c {
			first, from = c, repo
			break
		}
	}
	if first == nil {
		p.lines = append(p.lines, "no GitHub App key was found: run "+selfCommand()+" creds set "+config.GitHubAppKeySecret)
		return nil
	}
	differ := false
	var stuck []string
	for _, repo := range repos {
		if repo == from {
			continue
		}
		id, err := container(repo)
		if err != nil {
			return err
		}
		v, _, found, err := copyContainerNewest(ctx, p.store, keyCopy{container: config.GitHubAppKeySecret}, id)
		if err != nil {
			return err
		}
		if found && !bytes.Equal(v, first.value) {
			differ = true
		}
		clear(v)
		if a := p.lc.Repos[repo].GitHubAppID; a != "" && a != p.lc.Repos[from].GitHubAppID {
			stuck = append(stuck, repo)
		}
	}
	if differ {
		// The names are cut so the command at the end of the line survives the
		// screen bound.
		cmd := selfCommand() + " creds set " + config.GitHubAppKeySecret
		room := max((safetext.ScreenMax-len(cmd)-60)/2, 8)
		clip := func(s string) string { return safetext.Clip(safetext.Field(s), room) }
		line := "copied " + clip(from) + "'s GitHub App key; other repositories hold a different one"
		if len(stuck) > 0 {
			names := clip(stuck[0])
			if len(stuck) > 1 {
				names += fmt.Sprintf(" +%d", len(stuck)-1)
			}
			line = "copied " + clip(from) + "'s GitHub App key; the App ID differs on " + names + ": run " + cmd
		}
		p.lines = append(p.lines, safetext.Screen(line))
	}
	return nil
}

// copyContainerHolds says whether a container holds a readable version; the
// value is dropped at once.
func copyContainerHolds(ctx context.Context, store *bundleStore, c *gitCopy) (bool, error) {
	v, _, found, err := copyContainerNewest(ctx, store, keyCopy{container: c.logical}, c.container)
	clear(v)
	return found, err
}

// apply writes the bundle entries as one version, then the records into the
// local config. The value goes first: a record with no value serves nothing,
// and a value with no record is finished by the next run (its record is all
// that is then owed).
func (p *gitCopyPlan) apply(ctx context.Context, e *initEngine) error {
	if ws := p.writes(); len(ws) > 0 {
		raw := p.before.raw
		for _, c := range ws {
			var err error
			if raw, err = setBundleEntry(raw, c.key, string(c.value)); err != nil {
				return err
			}
		}
		if _, err := credsvc.ParseBundle(raw); err != nil {
			return credsDocRefusal(p.store.id, err)
		}
		st := report.New(report.Options{}).Step("credentials-git-copy")
		if _, err := bundleAddVerified(ctx, e.r.cmd, st, p.store, p.before, raw, nil); err != nil {
			return err
		}
	}
	var recs []config.BitbucketToken
	for _, c := range p.copies {
		if c.newRec {
			recs = append(recs, *c.rec)
		}
	}
	if len(recs) == 0 {
		return nil
	}
	w := &bitbucketStateWriters{sel: localcfg.Selection{Name: p.lc.Name, Path: e.path}}
	next := slices.Clone(e.lc.BitbucketTokens)
	for _, rec := range recs {
		next = withRecord(next, rec)
	}
	for _, rec := range recs {
		if err := w.writeRecord(e.r.w, rec); err != nil {
			return err
		}
	}
	e.lc.BitbucketTokens = next
	return nil
}

// gitCopyPolicyStage is the policy stage with the git copy as its first act:
// the node it publishes is derived from the records the copy writes.
type gitCopyPolicyStage struct {
	*policyMigrateStage
	eng *initEngine
}

func newGitCopyPolicyStage(e *initEngine, inner *policyMigrateStage) *gitCopyPolicyStage {
	return &gitCopyPolicyStage{policyMigrateStage: inner, eng: e}
}

func (s *gitCopyPolicyStage) Check(ctx context.Context) (initflow.Status, error) {
	st, err := s.policyMigrateStage.Check(ctx)
	if err != nil {
		return st, err
	}
	p, err := gitCopyRead(ctx, s.eng)
	if skip, ok := copySkipOf(err); ok {
		if skip.undone && st.State == initflow.Done {
			return initflow.Status{State: initflow.Skipped, Detail: skip.reason, Undone: true}, nil
		}
		return st, nil
	}
	if err != nil {
		return initflow.Status{}, err
	}
	defer p.release()
	if !p.owed() {
		// A Done stage is never applied, so its notes are only seen here.
		if st.State == initflow.Done && len(p.lines) > 0 {
			st.Detail = strings.Join(p.lines, "; ")
		}
		return st, nil
	}
	if st.State == initflow.Done {
		return initflow.Status{State: initflow.Todo, Detail: p.detail()}, nil
	}
	st.Detail = p.detail() + "; " + st.Detail
	return st, nil
}

func (s *gitCopyPolicyStage) Plan(ctx context.Context, env initflow.Env) (initflow.Plan, error) {
	pl, err := s.policyMigrateStage.Plan(ctx, env)
	if err != nil {
		return pl, err
	}
	p, err := gitCopyRead(ctx, s.eng)
	if _, ok := copySkipOf(err); ok || err != nil || !p.owed() {
		if p != nil {
			p.release()
		}
		return pl, nil
	}
	defer p.release()
	if pl.NothingToDo {
		return initflow.Plan{Detail: p.detail()}, nil
	}
	pl.Detail = p.detail() + "; " + pl.Detail
	return pl, nil
}

func (s *gitCopyPolicyStage) Apply(ctx context.Context, env initflow.Env) (initflow.Outcome, error) {
	detail, err := s.copyGitValues(ctx)
	if err != nil {
		return initflow.Outcome{}, err
	}
	out, err := s.policyMigrateStage.Apply(ctx, env)
	if err == nil && detail != "" {
		out.Changed = true
		out.Detail = detail + "; " + out.Detail
	}
	return out, err
}

func (s *gitCopyPolicyStage) copyGitValues(ctx context.Context) (string, error) {
	e := s.eng
	p, err := gitCopyRead(ctx, e)
	if skip, ok := copySkipOf(err); ok {
		if skip.undone {
			fmt.Fprintln(e.r.w, skip.reason)
		}
		return "", nil
	}
	if err != nil {
		return "", err
	}
	defer p.release()
	for _, l := range p.lines {
		fmt.Fprintln(e.r.w, l)
	}
	if !p.owed() {
		return "", nil
	}
	if err := p.apply(ctx, e); err != nil {
		return "", err
	}
	s.policyMigrateStage.forget()
	e.serviceMoves()
	return fmt.Sprintf("copied %d git value(s) into the credentials service's bundle", len(p.copies)), nil
}
