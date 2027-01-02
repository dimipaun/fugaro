package cli

import (
	"context"
	"strings"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/localcfg"
	"github.com/dimipaun/fugaro/internal/task"
)

// onBatch reports whether this launch's cloud run is a Cloud Batch job.
func (e *cloudEnv) onBatch() bool { return launchBackend(e.be) == backend.CloudBatch }

// batchLaunchRefusal is the launch's own arm for the Batch backend: the things
// a launch there needs that a launch on Cloud Run does not, judged before the
// claim is taken, before a budget token is minted and before any byte of the
// task is written -- so a launch it refuses leaves no task, no token, no claim
// and no execution behind (BR11, D3104, D3107).
//
// **It refuses a repository the credentials service does not serve** (BR11). A
// Batch job mounts nothing: `batch.secrets` was a job's Secret Manager mounts,
// and BR11 took the mount away with the rest of the code half of R10
// (internal/backend/batch/secrets.go), so a run there holds a model credential
// only where the credentials service carries its calls -- the same switch a
// Cloud Run run's job is judged by (credentialsServiceLaunchEnv, D146/D147).
// A launch the service does not serve would therefore start a Task whose first
// model call has nothing to make it with, which is the failure D143 exists to
// keep out of a run: the launcher, where a person is watching, is where it is
// refused.
//
// **It refuses an installation that has not opted in** (BR1, R3, R16, R17). A
// Batch run's identity is a ticket, and the ticket is the credentials service's
// -- a service an installation has only because `fugaro update` deployed it for
// a published opt-in fact (D3110 as amended, R2). A launch on a machine whose
// block carries no fact, or carries the written withdrawal, is a launch whose
// run could hold no identity at all, and the fact is the launch's own to read:
// R3's rule is that no launch reads the cloud to decide anything.
//
// Where the two disagree -- a machine whose local copy still says "in" after an
// operator withdrew it -- this gate admits the launch and the SERVICE refuses it
// at the launch route, which is the authority R17 names; a stale copy follows at
// its next `fugaro update` (O19). This one is the faster message, not the
// authority.
//
// **Cloud Run is not judged here.** A Cloud Run run's job still carries its own
// mounts where the service does not serve it (G17: the flip drops them only for
// a repository the service serves), so an unserved launch there is the launch
// it always was. What BR11 removes is Batch's second path to a credential, and
// with it the reason the two backends could disagree.
//
// **Why the repository and not the job.** The question is asked of the same
// function the launch hands the execution's environment with, and with the
// repository's own job -- the shape proxiedRepo's last question has, and the
// same policy mode. The two answers are one: an address this gate found is an
// address the execution is handed, and one it did not is a run this launch
// would start without a credential. A shared project job is served on the same
// switch a repository's own job is (B5.2), and the question of which job this
// launch runs on is launchProjectJobFor's, asked there and by the launch itself
// rather than a second time here.
//
// The switch reads the project's routing table, not the repository's file: the
// table is what tells a run its job mounts nothing and the service carries its
// calls (R3, D3171), so this gate hands the table's own question the same empty
// document read an unreadable checkout gets.
func batchLaunchRefusal(ctx context.Context, env *cloudEnv, spec *task.Spec) error {
	if !env.onBatch() {
		return nil
	}
	if err := batchOptInLaunchRefusal(env.lc, spec); err != nil {
		return err
	}
	if len(credentialsServiceLaunchEnv(env.lc, "", spec.Repo, env.policyMode(ctx), false)) > 0 {
		return nil
	}
	return userErr("a run of %s on cloud-batch needs the credentials service, and this installation does not serve it: run '%s update' or use cloud-run",
		spec.Repo, selfCommand())
}

// batchOptInLaunchRefusal is BR1's half of the gate above: the block's opt-in
// fact, read from the launch's own config, or the refusal of the launch with the
// fix that changes it (R3, R17, O15).
//
// The sentence is validate's and doctor's own (batchOptInRefusal and
// batchOptInFix, BR7): one field read by three callers, and a launch that
// spelled its own reason would send an operator somewhere the other two do not
// name. What the launch adds is only what a launch knows -- that nothing was
// created, and that a Batch run's identity is a ticket the service issues, so
// there is no launch to make without the fact.
//
// It is asked after the backend comparison, so a Cloud Run launch never reads
// it: the fact is Batch's alone and a config with no `batch:` block is every
// installation that never chose the backend.
func batchOptInLaunchRefusal(lc *localcfg.Config, spec *task.Spec) error {
	if lc == nil || lc.Batch.OptedIn() {
		return nil
	}
	return userErr("a run of %s cannot be launched on cloud-batch: %s. %s -- and a Batch run's identity is a ticket the installation's credentials service issues, so there is no launch to make without the fact and nothing was created; the selection publishes the fact, and '%s update' applies the compute root and deploys the service with it on (R2, R17)",
		spec.Repo, batchOptInRefusal(lc), batchOptInLaunchFix(lc), selfCommand())
}

// batchOptInLaunchFix is batchOptInFix's fix said for a launch, naming the
// withdrawal apart from the absence: a block that never carried the fact is told
// to opt in, and one that carries the WRITTEN withdrawal (R16, D3111) to opt in
// AGAIN -- the person reading it has an installation that chose Batch once and
// took it back, and the fix is the same selection a second time. The added word
// is the one a reader looking for what changed needs.
func batchOptInLaunchFix(lc *localcfg.Config) string {
	fix := batchOptInFix(lc)
	if lc.Batch == nil || !lc.Batch.OptInWithdrawn() {
		return fix
	}
	const first = "opt this installation in:"
	return "opt this installation in again:" + strings.TrimPrefix(fix, first)
}
