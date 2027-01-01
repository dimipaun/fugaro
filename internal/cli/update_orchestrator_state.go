package cli

import (
	"context"
	"fmt"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// raiseOrchestratorState allows the newest version of the orchestrator's state
// (orchestrator.RaisedPath) once every deployed service reads it. It writes that
// one node and no state: each writer raises its own on its next write, so a run
// in flight and its approval are untouched. It never fails an update.
func (e *initEngine) raiseOrchestratorState(ctx context.Context) {
	r := e.r
	if r.o.planOnly || e.lc == nil || e.lc.Budget == nil || e.lc.Budget.RTDBURL == "" {
		return
	}
	left := func(why string) {
		r.warn(fmt.Sprintf("the orchestrator state's version was not raised: %s", safetext.OneLine(why)))
	}
	db, err := newBudgetClient(ctx, e.lc.Budget.RTDBURL, e.lc.Endpoints.NoAuth)
	if err != nil {
		left(err.Error())
		return
	}
	if why := budgetDBUnadopted(ctx, e.lc, infra.NewDB(db, e.lc.Name, e.lc.GCPProject, ""), "the orchestrator state's version was not raised", selfCommand()+" update"); why != "" {
		r.warn(why)
		return
	}
	var v int
	etag, _, err := db.GetETag(ctx, orchestrator.RaisedPath, &v)
	if err != nil {
		left(err.Error())
		return
	}
	if v >= orchestrator.SchemaVersion {
		return
	}
	if why := e.stateReadersBehind(); why != "" {
		left(why)
		return
	}
	if err := db.PutIfMatch(ctx, orchestrator.RaisedPath, etag, orchestrator.SchemaVersion); err != nil {
		left(err.Error())
		return
	}
	fmt.Fprintf(r.w, "orchestrator: the state's version is now %d\n", orchestrator.SchemaVersion)
}

// stateReadersBehind is why a deployed service may still refuse the newest state,
// "" when none does. Unlike versionStampStage.held it holds on a read that
// failed: a state raised too early stops every launch of the daemon.
func (e *initEngine) stateReadersBehind() string {
	doc, _, err := e.recordedCredentialsImage()
	if err != nil {
		return err.Error()
	}
	if doc == nil {
		return ""
	}
	ver := releaseVersion()
	if ver == "" {
		return credentialsDevBuildHeld
	}
	stale, err := servicesImageStale(ver, doc)
	if err != nil {
		return err.Error()
	}
	if stale {
		return "the credentials service is not at this release yet"
	}
	return ""
}
