package cli

import (
	"context"
	"strings"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// update_mounts_gate.go is D3012's stop (docs/keys-through-service), the
// sibling of update_proxied.go for the model mounts KS14's release is the one
// that stops mounting.
//
// From the release that carries KS14 the module holds no model variable and no
// accessor clause on one, so the only mount a served repository's job keeps is
// the one Go's own spec puts there — and the spec drops every model mount of a
// repository the switch serves (dropModelMounts). That is safe exactly where
// the credentials service's bundle really serves the repository, which is what
// the run's one reading of it answers. Where the record says served but the
// bundle does not — the state an operator's last update left, since the read is
// refused for a run that is not a project owner and the record is then left as
// it was (readCredentialsBundle, D3006) — the apply would take the mount away
// from a job whose runs still read the key, and the repository would have
// nothing left to fall back to: no mount, and a service that holds no
// credential for it.
//
// So the run stops before the Terraform step, changes nothing, and names the
// one person who can settle it, which is copyNotOwnerReason's own sentence:
// only a project owner's `fugaro update` copies the keys into the bundle
// (D3006), and the run that copies is the run after which the drop is safe. It
// is not a confirmation and nothing waits: the refusal is a budget of its own
// (docs/no-prompt-policy), printed with the fix and no question.
//
// A repository with no model mount — a `vertex` one, whose runs read no
// credential of the service's — is never stopped: the spec drops nothing of
// its, so it keeps every mount it has and there is nothing to fall back from.
// That is the second condition below and it is read off the spec, never off the
// repository's name.

// refuseTheMountsDrop is repoEngine's gate, called once the spec of the root
// this run is about to apply exists and before the apply's first cloud call —
// beside refuseTheProxiedDrop, and for the same reason: the plan's own
// condition is what it judges, so exactly the applies that would take a mount
// away are judged and every other repository is left alone.
//
// It is the SPEC's answer and the run's one bundle reading: infra.RepoSpec's
// ServedModelSecrets names every model mount this apply takes from this
// repository's jobs — and is empty for a repository the switch does not serve,
// and for one that mounts no model credential at all — while
// credentialsBundleServes answers whether the service really holds what those
// runs would need. The two together are D3012's sentence: a repository whose
// deployed job still mounts a model key that this apply would take away, and
// whose bundle is not ready.
//
// A reading this run could not make is not a ready one: the fingerprint the
// record was left on belongs to a machine whose last run read the bundle, and
// this run has no answer to build a drop on. It refuses there too, which is the
// direction the command goes — a person who can read the bundle settles it in
// one run, and a run that went on with no answer would take the mounts away on
// the word of a reading that did not happen.
//
// --plan-only is exempt, like the other refusals that stop a CHANGE rather than
// report a contradiction (refuseTheProxiedDrop, Readiness's D11 gate): a
// planned-only run applies nothing, so no mount goes, and the plan it prints is
// the plan the applying run refuses until a project owner has copied the keys.
func (r *initRun) refuseTheMountsDrop(ctx context.Context, lc *localcfg.Config, outs infra.InstallationOutputs, pol *projectpolicy.Policy, spec infra.RepoSpec, repo, provider, auth string, accounts []string) error {
	if r.o.planOnly || lc == nil || outs.CredentialsService == nil {
		return nil
	}
	dropped := spec.ServedModelSecrets()
	if len(dropped) == 0 {
		return nil
	}
	// The run's one reading of the bundle, the same one the switch's record was
	// written from: a second one here could answer from another document.
	ready, record, why := r.credentialsBundleServes(ctx, credentialsServiceProbe(lc, outs), pol, repo, auth, accounts, provider)
	if record && ready {
		return nil
	}
	if !record {
		why = "this run could not read the credentials service's bundle, so nothing answers whether it serves the repository"
	}
	if why == "" {
		why = "the credentials service's bundle does not serve the repository"
	}
	return userErr("this update would take the model mounts %s off %s's jobs and %s, so the repository would have no mount left to fall back on: nothing has been applied. A project owner of %s must run %s once — that run copies the installation's model keys into the credentials service's bundle — and this command is the one to run after it",
		strings.Join(dropped, ", "), spec.Name, why, safetext.Field(lc.GCPProject), selfCommand()+" update")
}
