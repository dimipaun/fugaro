package cli

import (
	"cmp"
	"context"
	"fmt"
	"maps"
	"slices"
	"strings"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/creds"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/runner"
	"github.com/dimipaun/fugaro/internal/task"
)

// doctorBitbucketOwnTokenSharedJob is doctor's one warning about a Bitbucket
// repository's own copy (plan task T2.4, D466, D2302: a shared Bitbucket job
// holds no credential at all and the credentials service's proxy serves it
// from the project's token, paired by the profile).
//
// A repository is on a shared Bitbucket job exactly when the launcher puts it
// there, read the way the launcher reads it: the provider's default profile
// (runner.ProjectJobDefaultJobShape, which launchProjectJobFor and the runner's
// candidate logic both call), whether a shared job serves that profile's
// provider at all (sharedJobProvider — internal/infra's SharedJobProvider,
// which the deployer skips the profile by and launchProjectJobFor keeps the
// repository on its per-repository job for), and a node that admits the
// repository to it. A workflow that
// names another profile is not this check's business: doctor resolves the
// provider default and says nothing about a selection only the repository's
// fugaro.yaml knows.
//
// What it warns about is a fact, never a defect in the configuration: the
// repository's own enabled copy is unreachable from its shared path and is
// still what its per-repository jobs mount. So it reads metadata only — one
// listing per admitted repository, by labels, never a value, as
// doctorProjectSecrets and doctorSecrets do — and an installation it cannot
// read (no Secret Manager endpoint, a listing that did not answer) says
// nothing rather than failing.
func doctorBitbucketOwnTokenSharedJob(ctx context.Context, projects projectpolicy.ProjectResolver, lc *localcfg.Config, p *projectpolicy.Policy) []doctorCheck {
	repos := doctorBitbucketSharedRepos(ctx, projects, lc, p)
	if len(repos) == 0 {
		return nil
	}
	if lc.Endpoints.NoAuth && lc.Endpoints.SecretManager == "" {
		// Fakes only, and no fake for Secret Manager: the same guard
		// doctorProjectSecrets makes.
		return nil
	}
	sm, err := gcp.NewSecrets(ctx, gcp.Options{GCPProject: lc.GCPProject, Region: lc.Region,
		Endpoints: gcp.Endpoints{SecretManager: lc.Endpoints.SecretManager, NoAuth: lc.Endpoints.NoAuth}})
	if err != nil {
		return nil
	}
	var out []doctorCheck
	for _, r := range repos {
		list, err := sm.List(ctx, map[string]string{
			gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: r.label, gcp.LabelSecret: config.BitbucketSecret})
		if err != nil {
			// A read that did not answer is not "no own copy": the check warns
			// about what it could see, and this repository said nothing.
			continue
		}
		if !projectSecretEnabled(list)[config.BitbucketSecret] {
			continue
		}
		out = append(out, doctorCheck{ID: "bitbucket-own-token-shared-job", Severity: "warning",
			Problem: fmt.Sprintf("%s's own %s copy holds an enabled version: its shared job holds no token and the proxy serves it from the project's token; its own copy applies only to its per-repository jobs",
				pluginwire.Printable(r.name), config.BitbucketSecret),
			Fix: "leave the copy as it is if this repository still has a per-repository job, which is what reads it, or disable the repository copy's versions (gcloud secrets versions disable) if it has none: " + selfCommand() + " secrets rm is the project-wide copy's command and does not reach a repository's own"})
	}
	return out
}

// doctorBitbucketSharedRepo is one repository this machine's config names that
// the published node puts on a shared Bitbucket job: the name as the config
// spells it, for the warning, and the Secret Manager label of its own
// containers, for the listing.
type doctorBitbucketSharedRepo struct {
	name  string
	label string
}

// doctorBitbucketSharedRepos are the repositories admitted to a shared
// Bitbucket job, resolved the way a launch resolves them and in the config's
// own order (the names are sorted, so two runs print the same lines).
//
// The two questions are asked of one repository at a time and in this order:
// the default profile (with no default the repository keeps its
// per-repository job), and only then the node's admission.
func doctorBitbucketSharedRepos(ctx context.Context, projects projectpolicy.ProjectResolver, lc *localcfg.Config, p *projectpolicy.Policy) []doctorBitbucketSharedRepo {
	if p == nil {
		return nil
	}
	var out []doctorBitbucketSharedRepo
	for _, name := range slices.Sorted(maps.Keys(lc.Repos)) {
		provider := lc.Repos[name].Provider
		if provider == "" {
			continue
		}
		canonical, err := projectpolicy.Canonical(provider, name)
		if err != nil {
			continue
		}
		profile := runner.ProjectJobDefaultJobShape(p)
		if profile == "" || !sharedJobProvider(provider) {
			// No shared job serves this repository, so the launcher keeps it on
			// its per-repository job — the one that mounts the copy.
			continue
		}
		admitted, err := p.AdmitsIn(ctx, projects, profile, canonical)
		if err != nil || !admitted {
			continue
		}
		slug, err := task.Slug(provider, name)
		if err != nil {
			continue
		}
		label, err := gcp.RepoLabel(slug)
		if err != nil {
			continue
		}
		out = append(out, doctorBitbucketSharedRepo{name: name, label: label})
	}
	return out
}

// doctorProjectPins names each Bitbucket project an entry names that has no
// pinned UUID, and each pin whose key now resolves to another project (R5).
func doctorProjectPins(ctx context.Context, projects *bbProjects, lc *localcfg.Config, p *projectpolicy.Policy) []doctorCheck {
	if p == nil {
		return nil
	}
	lists := [][]string{p.AllowRepos}
	if p.BitbucketToken != nil {
		lists = append(lists, p.BitbucketToken.AllowRepos)
	}
	if p.BitbucketTokens != nil {
		for _, e := range p.BitbucketTokens.Entries {
			lists = append(lists, e.Coverage)
		}
	}
	for _, a := range p.Accounts {
		lists = append(lists, a.Reach())
	}
	named := map[string]bool{}
	for _, list := range lists {
		for _, e := range list {
			if ws, key, _, ok := projectpolicy.ProjectPattern(e); ok {
				named[strings.ToLower(ws+"/"+key)] = true
			}
		}
	}
	// The secret lists spell a project without the provider.
	for _, secrets := range []map[string]config.ProjectSecret{lc.ProjectSecrets, lc.WorkflowSecrets} {
		for _, s := range secrets {
			for _, e := range s.AllowDataTo {
				if seg := strings.Split(e, "/"); len(seg) == 3 {
					named[strings.ToLower(seg[0]+"/"+seg[1])] = true
				}
			}
		}
	}
	var out []doctorCheck
	var pinned, unpinned []string
	for _, name := range slices.Sorted(maps.Keys(named)) {
		if _, ok := pinOf(p.BitbucketProjectPins, name); ok {
			pinned = append(pinned, name)
		} else {
			unpinned = append(unpinned, name)
		}
	}
	// Asked as pin questions: a repository lookup has the pins applied, so a
	// reused key would answer "none" and never be seen.
	var ans creds.PersonProjectsAnswer
	var askErr error
	if len(pinned) > 0 {
		req, err := pinRequest(ctx, lc, pinned)
		if err == nil && len(req.Pins) > 0 {
			req.Repositories = nil
			ans, err = askPins(ctx, lc, req)
		}
		askErr = err
	}
	for _, name := range pinned {
		was, _ := pinOf(p.BitbucketProjectPins, name)
		if got, _ := pinOf(ans.Pins, name); got != "" && !strings.EqualFold(got, was) {
			out = append(out, doctorCheck{ID: "bitbucket-project-repointed", Severity: "warning",
				Problem: fmt.Sprintf("Bitbucket project %s is now another project than the pinned one; only the pinned one is admitted", pluginwire.Printable(name)),
				Fix:     "to take it: remove every entry naming it, " + selfCommand() + " project policy publish, add again, " + selfCommand() + " update"})
		}
	}
	if len(unpinned) > 0 {
		out = append(out, doctorCheck{ID: "bitbucket-project-unpinned", Severity: "warning",
			Problem: "Bitbucket projects matched by key, not pinned: " + pluginwire.Printable(namesCapped(unpinned)),
			Fix:     selfCommand() + " project policy publish"})
	}
	if err := cmp.Or(projects.failure(), askErr); err != nil {
		out = append(out, doctorCheck{ID: "bitbucket-project-unread", Severity: "warning", unread: true,
			Problem: oneLineCLI(err.Error()), Fix: "rerun doctor when the credentials service answers"})
	}
	return out
}
