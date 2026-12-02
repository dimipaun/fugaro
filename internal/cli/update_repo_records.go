package cli

import (
	"context"
	"fmt"
	"maps"
	"os"
	"reflect"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

// convergeEnrolledRecords writes each enrolled repository's local-config entry
// from its default branch, which is the write `fugaro update --repo` made in
// that repository's own checkout (writeRepoConfig) and the one fact that made a
// second command necessary: a repository the project's list names but this
// machine's config records no provider for was walked by no stage — the list's
// reader answers the repository whole (readEnrolledRepos), but the provider
// every reader of the entry resolves through (repoProviderOf, usedProviders)
// was only ever written from a checkout. So the policy stage after this one had
// no provider to write a default profile for, the drift note sent the owner
// into that checkout, and one plain `fugaro update` left the entry, the
// credentials-service record and the shared config to `--repo .` — the second
// command the update HARD RULE forbids.
//
// It writes once for the whole project and publishes the shared config once,
// the way the checkout's door does for its one repository, and it carries over
// the fields the door is not the author of (repoEntryFrom: claude_accounts and
// the two credentials-service facts), so the two doors cannot disagree about an
// entry. A repository this run could not read, or whose spec cannot be composed
// from its default branch, is named in one line and left as it was (R13).
//
// The engine's own config joins the file in the same step, so the policy stage
// reads the providers this run just recorded and writes the default profiles
// that admit them (createDefaultProfiles), and the walk that calls this admits
// the repository in this same run.
func (r *initRun) convergeEnrolledRecords(ctx context.Context, e *initEngine, views []repoView, policy *projectpolicy.Policy, outs infra.InstallationOutputs) {
	lc := e.lc
	path := r.res.Config
	if path == "" || lc == nil {
		// A shared selection holds no file of its own; the door's own write is
		// what a machine with one gets.
		return
	}
	old, err := os.ReadFile(path)
	if err != nil {
		// A run that cannot read the file it would write says nothing: the
		// Installation stage's own write already reported it, and this pass is
		// not the run's local-config write.
		return
	}
	cur, err := localcfg.Parse(old)
	if err != nil {
		return
	}
	next := *cur
	next.Repos = maps.Clone(cur.Repos)
	if next.Repos == nil {
		next.Repos = map[string]localcfg.Repo{}
	}
	changed := false
	for _, v := range canonicalViews(views) {
		if !v.Read() {
			continue
		}
		spec, err := infra.Repo(infra.Inputs{LC: lc, Repo: v.Repo, Cfg: v.Cfg, Policy: policy, Installation: outs, GitHubAppID: r.o.githubAppID})
		if err != nil {
			r.warn(fmt.Sprintf("note: %s's local config entry was not written: its spec could not be composed from its default branch (%s)", oneLineCLI(v.Repo), oneLineCLI(err.Error())))
			continue
		}
		key := repoConfigKey(cur, spec.Name)
		entry := repoEntryFrom(spec, v.Cfg, cur.Repos[key])
		if reflect.DeepEqual(cur.Repos[key], entry) {
			continue
		}
		next.Repos[key] = entry
		changed = true
	}
	if !changed {
		return
	}
	// The write is the door's own, confirmation included (r.res.Applied): a
	// plain update has consented to the cloud writes by this stage, and a
	// session that only plans reads the diff instead of a write it did not make.
	if err := r.writeLocalConfig(&next, path, old, r.res.Applied); err != nil {
		r.warn("note: the repositories' local config entries were not written: " + oneLineCLI(err.Error()))
		return
	}
	// The engine's config joins the file in one step, and only the member this
	// pass wrote: another stage's write must not be undone by a whole-config
	// copy taken before it ran.
	e.lc.Repos = next.Repos
	if !r.o.planOnly {
		r.publishSharedConfig(ctx, &next)
	}
}
