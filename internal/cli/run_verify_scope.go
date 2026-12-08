package cli

// run_verify_scope.go is S1 (docs/test-level-selection/verify-scope.md): the
// launch's verify scope, --verify-run and --verify-packages, which a run hands
// to every test verify of its own as FUGARO_VERIFY_RUN and
// FUGARO_VERIFY_PACKAGES. It holds the flags' validation, the refusal of the
// scope on a review job, and the launch gate that keeps a scoped task off a job
// image whose runner cannot read it.

import (
	"context"
	"fmt"
	"io"
	"regexp"

	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/task"
)

// verifyScopeSince is the first fugaro release whose runner reads the task's
// verify_run/verify_packages and hands them to the verify command (F5): a
// runner before it refuses the whole spec at bootstrap (task.Parse decodes with
// DisallowUnknownFields), the window D3448 accepts for the CLI's own stamp and
// which a scoped launch may not fall into, since the fields are the caller's
// and no upgrade can be asked of a task that already carries them. Like every
// other *Since judge it is a release, and the release that ships the fields
// verifies it against the tag it cuts.
const verifyScopeSince = "0.37.0"

// verifyScopeFlag validates the two flags before the cloud is opened: the two
// are set together or not at all (a -run filter applies to the packages it is
// given), and the expression is compiled here rather than at the run's first
// verify after the container was paid for. task.Validate repeats both rules at
// the spec, where every writer of a task passes; this is the same refusal with
// the flag named, before anything is stored.
func verifyScopeFlag(o *runOptions) error {
	switch {
	case o.verifyRun != "" && o.verifyPackages == "":
		return userErr("--verify-run needs --verify-packages: a -run filter applies to the packages it is given")
	case o.verifyPackages != "" && o.verifyRun == "":
		return userErr("--verify-packages needs --verify-run: the packages are what the -run filter applies to")
	case o.verifyRun != "":
		if _, err := regexp.Compile(o.verifyRun); err != nil {
			return userErr("--verify-run %q is not a valid regular expression: %v", o.verifyRun, err)
		}
	}
	return nil
}

// refuseVerifyScopeOnReview refuses the scope on a mode: review recipe: a review
// run reviews a pull request and runs no task of its own, so reviewSpec builds
// no field for it and the filter would reach nothing. Every other launch shape
// writes the fields.
func refuseVerifyScopeOnReview(o *runOptions, recipeName string) error {
	if o.verifyRun != "" || o.verifyPackages != "" {
		return userErr("--verify-run and --verify-packages scope a task's own verify, and --recipe %s reviews a pull request instead", recipeName)
	}
	return nil
}

// refuseVerifyScopeOnOlderImage is the verify scope's check at launch, and
// createTask makes it: the two fields are additions a runner decodes strictly,
// so a task that carries them onto an image whose runner predates
// verifyScopeSince dies at bootstrap — a container paid for that never runs its
// first stage. Unlike the runner floor's gate this one does not need the CLI's
// own stamp: a development build stamps nothing (D3449) and its scoped task is
// refused here all the same, since the fields reach the image whatever launched
// them.
//
// Nothing is refused on what cannot be read: no build record, a record stating
// no base, or a base that names no release is a job image whose runner the
// launcher cannot place, and that carries on with one line in the log (D3467,
// "unknown is not older"). A clone or checkout: shared workflow is not judged,
// for the reason the runner floor's gate gives: its job runs a different image.
func refuseVerifyScopeOnOlderImage(ctx context.Context, env *cloudEnv, slug string, spec *task.Spec, warn io.Writer) error {
	if spec.VerifyRun == "" && spec.VerifyPackages == "" {
		return nil
	}
	_, _, clone, shared, _, err := launchWorkflowShape(ctx, env, spec)
	if err != nil || clone || shared {
		return nil
	}
	ref, found, err := jobImageBaseRef(ctx, env, slug, spec)
	switch {
	case err != nil:
		fmt.Fprintf(warn, "warning: the job image's build record could not be read (%s); whether its runner reads this launch's verify scope is not checked\n", oneLineCLI(err.Error()))
		return nil
	case !found:
		return nil
	}
	if why := baseReleaseUnknown(ref); why != "" {
		fmt.Fprintf(warn, "warning: the job image of %s workflow %s %s; whether its runner reads this launch's verify scope is not checked\n", spec.Repo, spec.Workflow, why)
		return nil
	}
	rel, ok := releaseOf(ref)
	if !ok || !imagePredates(rel, verifyScopeSince) {
		return nil
	}
	return userErr("the job image of %s workflow %s was built from base image %s, which predates the task's verify scope (fugaro %s); run fugaro update in its checkout", spec.Repo, spec.Workflow, pluginwire.Printable(ref), verifyScopeSince)
}
