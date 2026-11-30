package cli

import (
	"context"
	"errors"
	"fmt"
	"io"

	"github.com/dimipaun/fugaro/internal/blobx"
	"github.com/dimipaun/fugaro/internal/imagecheck"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/selfupgrade"
	"github.com/dimipaun/fugaro/internal/task"
)

// belowRunnerFloor reports whether a build record's base_ref names a release
// older than selfupgrade.MinRunner. The release is read the way every other
// *Since judge reads it (releaseOf over the record's BaseRef), so an image
// built from a base that names no release — a dev build, a hand-pushed image, a
// mirror without a release tag — is not below the floor: it is not judged at
// all, and the caller says so in the log (D3467, "unknown is not older").
func belowRunnerFloor(baseRef string) bool {
	rel, ok := releaseOf(baseRef)
	return ok && imagePredates(rel, selfupgrade.MinRunner)
}

// baseReleaseUnknown is why a build record does not place the runner its image
// holds, "" when it does: the record states no base at all, or one that names
// no release. Such an image is neither rebuilt on the floor's account nor
// refused at launch, and both stages say which record it was rather than
// judging it (D3467).
func baseReleaseUnknown(baseRef string) string {
	if baseRef == "" {
		return "does not say which base image it was built from"
	}
	if _, ok := releaseOf(baseRef); !ok {
		return "was built from " + pluginwire.Printable(baseRef) + ", which is not a release image"
	}
	return ""
}

// refuseBelowRunnerFloor is the runner floor's check at launch, and createTask
// makes it: every launch path stores its task there, and the launcher stamps
// that task with the release it ran as (VS2, VS5: task.Spec.CLIVersion), which
// a runner reads before anything else and upgrades itself in place to
// (selfupgrade.Ensure). A runner older than selfupgrade.MinRunner cannot: it
// refuses the whole stamped task at bootstrap (task.Parse decodes with
// DisallowUnknownFields), which is D3448's window — a container paid for that
// dies before its first stage. So a launch onto such an image is refused here
// instead, in one line naming `fugaro update` (D3467), the command whose images
// stage rebuilds the image and waits.
//
// The gate is asked exactly where the stamp is written, and that is why it is
// here: a development build stamps nothing (D3449), so its task asks no upgrade
// and dies of none — that run goes, and every field an image's older runner
// cannot read is dropped by the skew gate beside this one (baseBranchSkew,
// reviewSpecSkew). The stamp is the one field that cannot be dropped: dropping
// it would run the task under a release the launcher did not choose, silently.
//
// Nothing is refused on what cannot be read: no build record, a record stating
// no base, or a base that names no release is a job image whose runner the
// launcher cannot place, and that carries on with one line in the log.
//
// A checkout: clone or checkout: shared workflow is not judged here at all: its
// job runs the installation's base image or a shared image rather than this
// repository's own derived one, so this workflow's derived-image record — which
// outlives the switch to clone or shared and is what the launcher would read —
// says nothing about the runner the run gets. Both of those carry the same
// 0.30.0 floor themselves, judged on the ref they really run
// (checkCloneImageSince's l8Since and checkSharedImageSince).
func refuseBelowRunnerFloor(ctx context.Context, env *cloudEnv, slug string, spec *task.Spec, warn io.Writer) error {
	if spec.CLIVersion == "" {
		return nil
	}
	_, _, clone, shared, _, err := launchWorkflowShape(ctx, env, spec)
	if err != nil || clone || shared {
		return nil
	}
	ref, found, err := jobImageBaseRef(ctx, env, slug, spec)
	switch {
	case err != nil:
		fmt.Fprintf(warn, "warning: the job image's build record could not be read (%s); whether its runner can upgrade itself is not checked\n", oneLineCLI(err.Error()))
		return nil
	case !found:
		return nil
	}
	if why := baseReleaseUnknown(ref); why != "" {
		fmt.Fprintf(warn, "warning: the job image of %s workflow %s %s; whether its runner can upgrade itself is not checked\n", spec.Repo, spec.Workflow, why)
		return nil
	}
	if belowRunnerFloor(ref) {
		return userErr("the job image of %s workflow %s was built from base image %s, whose runner is too old to upgrade itself; run fugaro update in its checkout", spec.Repo, spec.Workflow, pluginwire.Printable(ref))
	}
	return nil
}

// jobImageBaseRef is the base image the job this launch starts was built FROM,
// as its build record says: the catalog entry's record when the project serves
// the repository with one (the entry is the deployed job's image, so the
// repository's own record is not what runs, launchCatalogEntry), else the
// workflow's own. found is false when there is no record at all to read, which
// is a job image no build has written and so no floor answer either way.
func jobImageBaseRef(ctx context.Context, env *cloudEnv, slug string, spec *task.Spec) (ref string, found bool, err error) {
	b, err := env.recordBucket(ctx)
	if err != nil {
		return "", false, err
	}
	if entry, ok := launchCatalogEntry(ctx, env, slug, spec); ok {
		rec, err := catalogEntryRecord(ctx, b, catalogEntrySlugs(ctx, env, slug, entry), entry.Name)
		if err != nil {
			return "", false, err
		}
		if rec == nil {
			return "", false, nil
		}
		return rec.BaseRef, true, nil
	}
	data, _, err := b.Read(ctx, imagecheck.RecordKey(slug, spec.Workflow))
	switch {
	case errors.Is(err, blobx.ErrNotExist):
		return "", false, nil
	case err != nil:
		return "", false, err
	}
	rec, err := imagecheck.ParseRecord(data)
	if err != nil {
		return "", false, err
	}
	return rec.BaseRef, true, nil
}
