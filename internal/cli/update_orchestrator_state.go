package cli

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/initflow"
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
// failed: a state raised too early stops every launch of the daemon. The image
// the tfvars record is written before its apply, so it counts only once this run
// has applied it or found it applied.
func (e *initEngine) stateReadersBehind() string {
	for _, st := range e.r.res.Stages {
		if st.Name != initflow.Installation && st.Name != initflow.CredentialsService {
			continue
		}
		switch st.State {
		case initflow.Done, initflow.Changed, initflow.Skipped:
		default:
			why := st.Detail
			if why == "" {
				why = string(st.State)
			}
			return fmt.Sprintf("%q did not finish: %s", initflow.DisplayName(st.Name), safetext.Clip(why, 36))
		}
	}
	if !e.r.servicesApplied {
		if line := e.r.deferredLine(); line != "" {
			return safetext.Clip(line, 90)
		}
		return "this update did not apply the installation's services"
	}
	doc, _, err := e.recordedCredentialsImage()
	if err != nil {
		return err.Error()
	}
	if doc == nil {
		if e.credentialsServiceRecorded() {
			return "this machine has no record of the credentials service's image"
		}
		return e.frontDoorBehind()
	}
	ver := releaseVersion()
	if ver == "" {
		return credentialsDevBuildHeld
	}
	behind, err := serviceBehind(ver, doc)
	if err != nil {
		return err.Error()
	}
	if behind != "" {
		return behind + " is not at this release yet"
	}
	return e.frontDoorBehind()
}

// frontDoorBehind holds for a deployed coordinator front door, which refuses a
// version it does not know too. Its image is the history image's "latest", which
// names no release, so nothing here can show that it is new enough.
func (e *initEngine) frontDoorBehind() string {
	if e.wd == nil {
		return ""
	}
	doc, err := e.installationVars()
	if err != nil {
		return err.Error()
	}
	var door struct {
		MCPServer *infra.MCPServerSpec `json:"mcp_server"`
	}
	if err := json.Unmarshal(doc, &door); err != nil {
		return err.Error()
	}
	if door.MCPServer != nil {
		return "the coordinator's front door runs an image that names no release"
	}
	return ""
}
