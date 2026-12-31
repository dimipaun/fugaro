package cli

import (
	"context"
	"fmt"
	"os"

	"github.com/dimipaun/fugaro/internal/backend/gcp"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// retireSharedJobBitbucketCopies is the doctor gap `bitbucket-own-token-shared-job`
// warns about, made part of the one command the upgrade is: a repository the
// published node puts on a shared Bitbucket job holds no credential at run time
// -- the shared job mounts none and the credentials service's proxy serves it
// from the project's token (D466, D2302) -- so the repository's own
// bitbucket-token copy is dead weight, and a stale copy that expires breaks
// `fugaro update`'s own lift read (issue #5122).
//
// So the update disables the enabled versions of that copy itself, through the
// same Secret Manager client the other secret writes use. It never deletes the
// container or a version: disabled is reversible, and an operator who puts the
// repository back on a per-repository job can enable them again. A repository
// the check keeps on its per-repository job -- one no shared job serves, or a
// profile that mounts the token -- is left exactly as it is, which is the
// check's own condition (doctorBitbucketSharedRepos).
//
// It runs where the other secret writes run, the installation root's plan
// inputs, and only on the update door: `setup` creates an installation and
// `--repo` converges one checkout, and neither is the one command that carries
// a whole project forward. Every state it cannot act in is a warning and the
// converge goes on -- a read that did not answer says so rather than reading as
// "no copy", and a copy that could not be disabled is left for a later update.
// A coding agent's session is refused like every other cloud write
// (agentMarker): it is handed the one command to run at a person's own
// terminal, and only where there is really a copy to disable.
func (r *initRun) retireSharedJobBitbucketCopies(ctx context.Context, lc *localcfg.Config) {
	if lc == nil || r.o.doorName() != updateDoor.name || r.o.planOnly {
		return
	}
	// The node is read as the check reads it (doctorBitbucketSharedRepos): a run
	// that read no node, or one whose profiles put no repository on a shared
	// Bitbucket job, has nothing to disable.
	p, _, err := r.policyMemo().read(ctx, lc)
	if err != nil || p == nil {
		return
	}
	projects := r.bbProjects(lc)
	repos := doctorBitbucketSharedRepos(ctx, projects, lc, p)
	if err := projects.failure(); err != nil {
		r.warn(fmt.Sprintf("some %s copies were not retired: %s", config.BitbucketSecret, safetext.FieldErr(err)))
	}
	if len(repos) == 0 {
		return
	}
	if lc.Endpoints.NoAuth && lc.Endpoints.SecretManager == "" {
		// Fakes only, and no fake for Secret Manager: the same guard the check
		// and doctorProjectSecrets make.
		return
	}
	svc, err := gcp.NewSecrets(ctx, gcpOptions(lc))
	if err != nil {
		r.warn(fmt.Sprintf("a repository's own %s copy was not retired: %s", config.BitbucketSecret, safetext.FieldErr(err)))
		return
	}
	// The copies with an enabled version, read before anything is written: a
	// read that did not answer names its cause and leaves that repository's copy
	// alone, and a repository with no enabled copy is not this step's to touch.
	type copyToDisable struct{ name, id string }
	var found []copyToDisable
	for _, repo := range repos {
		list, err := svc.List(ctx, map[string]string{
			gcp.LabelManaged: gcp.ManagedValue, gcp.LabelRepo: repo.label, gcp.LabelSecret: config.BitbucketSecret})
		if err != nil {
			r.warn(fmt.Sprintf("%s's own %s copy was not retired: its container could not be read (%s)", repo.name, config.BitbucketSecret, safetext.FieldErr(err)))
			continue
		}
		for _, s := range list {
			if s.Latest != "" {
				found = append(found, copyToDisable{name: repo.name, id: s.ID})
			}
		}
	}
	if len(found) == 0 {
		return
	}
	if agentMarker(os.Getenv, r.stdinTerminal()) != "" && !r.gateUnderway() {
		r.warn(fmt.Sprintf("a repository's own %s copies were not retired: a coding agent's session makes no cloud writes. Run `%s update` in your own terminal", config.BitbucketSecret, selfCommand()))
		return
	}
	for _, cp := range found {
		n, err := svc.DisableEnabledVersions(ctx, cp.id)
		if err != nil {
			r.warn(fmt.Sprintf("%s's own %s copy was not fully disabled (%s); fix that and run `fugaro update` again", cp.name, config.BitbucketSecret, safetext.FieldErr(err)))
			continue
		}
		fmt.Fprintf(r.screen(), "%s's own %s copy retired (%d %s): runs use the project's token\n",
			cp.name, config.BitbucketSecret, n, plural(n, "version", "versions"))
	}
}
