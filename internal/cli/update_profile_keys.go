package cli

import (
	"context"
	"fmt"
	"os"
	"strings"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// update_profile_keys.go is plan task P2 of docs/job-model (F8): the retired
// profile keys — secrets, allow_repos, claude_accounts, timeout_class — taken
// out of the published policy in place, with no version bump, so a run and a
// service of the release behind keep reading the node.
//
// It is a tail step and not a stage: the policy stage of the same converge
// republishes the node whole, Profile.MarshalJSON writes the retired keys back
// into it (P1, so a release N−1 reader validates), and the removal is what this
// release adds on top — so it runs after the converge, over the node this run
// leaves behind. It is the shape rewriteLayerRouting has (update_layer_routing.go):
// one reader against the node's own bytes, one guarded write, and no state of it
// may fail the update (the HARD RULE).
//
// `provider` stays in the node, and that is the whole of the difference between
// this step and the spec's "five keys": a reader of this same release still
// requires it (projectpolicy.RetiredProfileKeys documents why). What leaves is
// the four keys whose absence every reader this release ships already tolerates.

// The step's line and warnings, each a constant because a person reads them.
const (
	// profileKeysStep is the name the step's own line is reported under.
	profileKeysStep = "Removing retired policy keys"
	// profileKeysLine is what a run that removed some says.
	profileKeysLine = "removed %s from every policy profile: no release reads them any more"
	// profileKeysWarn is the read's failure: the node still writes the keys.
	profileKeysWarn = "the policy still writes %s: %s"
	// profileKeysWriteWarn is the write's failure.
	profileKeysWriteWarn = "the policy still writes %s: writing it failed (%s)"
	// profileKeysRecordWarn is the generation record's failure, after the write
	// landed: the removal stands and the next update records the generation.
	profileKeysRecordWarn = "removed %s from every policy profile, but recording the generation failed (%s): the next update records it"
	// profileKeysAgentWarn is a coding agent's session, which makes no cloud
	// writes; the command is interpolated so no message names it literally.
	profileKeysAgentWarn = "the policy still writes %s: a coding agent's session makes no cloud writes. Run `%s update` in your own terminal"
)

// profileKeysNames is RetiredProfileKeys as one person reads them.
func profileKeysNames() string { return strings.Join(projectpolicy.RetiredProfileKeys, ", ") }

// removeRetiredProfileKeys is the step: the retired profile keys out of the
// published node, in place and undated. It asks nothing, it is the update
// door's alone, and it warns where it cannot write rather than failing the
// update — the keys it could not remove are ones this release still reads.
func (e *initEngine) removeRetiredProfileKeys(ctx context.Context) {
	r, o := e.r, e.r.o
	if o.doorName() != updateDoor.name || o.planOnly || o.forget || o.printVars {
		return
	}
	// A project with no shared budget backend has no published node to rewrite:
	// the node is the database's, and doctor's policy-published check is where
	// the missing backend is said.
	if e.lc == nil || e.lc.Budget == nil || e.lc.Budget.RTDBURL == "" {
		return
	}
	db, err := newBudgetClient(ctx, e.lc.Budget.RTDBURL, e.lc.Endpoints.NoAuth)
	if err != nil {
		r.warn(fmt.Sprintf(profileKeysWarn, profileKeysNames(), safetext.FieldErr(err)))
		return
	}
	// The one ownership question every writer into that database asks, before
	// anything is read out of it or written into it (budgetDBUnadopted): a
	// database that is not this installation's is not this step's to change.
	if why := budgetDBUnadopted(ctx, e.lc, infra.NewDB(db, e.lc.Name, e.lc.GCPProject, ""), "the policy was left as it is", selfCommand()+" update"); why != "" {
		r.warn(why)
		return
	}
	etag, found, raw, err := readPolicyNode(ctx, db, e.lc)
	if err != nil {
		r.warn(fmt.Sprintf(profileKeysWarn, profileKeysNames(), safetext.FieldErr(err)))
		return
	}
	if !found {
		return
	}
	out, removed, err := projectpolicy.RemoveRetiredProfileKeys(raw)
	if err != nil {
		r.warn(fmt.Sprintf(profileKeysWarn, profileKeysNames(), safetext.FieldErr(err)))
		return
	}
	// Nothing to say on the second run over this installation: the node carries
	// none of the keys, so the step is a silent no-op after the removal.
	if len(removed) == 0 {
		return
	}
	names := strings.Join(removed, ", ")
	// Then the session: this step rewrites the published node, which is a cloud
	// write, and a coding agent's session makes none. The keys the node really
	// wrote are what the warning names — this release still reads them, so a
	// step that left them is not silent about it.
	if agentMarker(os.Getenv, r.stdinTerminal()) != "" {
		r.warn(fmt.Sprintf(profileKeysAgentWarn, names, selfCommand()))
		return
	}
	if err := db.PutIfMatch(ctx, projectpolicy.PathShared(), etag, out); err != nil {
		r.warn(fmt.Sprintf(profileKeysWriteWarn, names, safetext.FieldErr(err)))
		return
	}
	// The write bumps the node's generation, and this machine's file records the
	// generation it was written from: a record left at the policy stage's own
	// generation — the one it read before this step rewrote the node — is a
	// difference the next update would report and record, a step that changes
	// nothing (`rewriteTheLayer` records its own write for the same reason). The
	// removal stands whatever the record does, so a failure here is a warning.
	if err := recordPublishedGeneration(ctx, r.w, db, e.lc, e.path, out, nil); err != nil {
		r.warn(fmt.Sprintf(profileKeysRecordWarn, names, safetext.FieldErr(err)))
		return
	}
	fmt.Fprintf(r.w, profileKeysLine+"\n", names)
}
