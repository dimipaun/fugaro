package runner

import (
	"context"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/engine"
	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// An update drops a removed engine while a run is paused (D5173). The resume
// is a new execution on a copy of the paused task, and it resolves its engine
// again from the node as it then is (F19).

// resumedOnEngine is the resume of a run paused while the node held V8, at
// bootstrap over a node whose catalog and picks are now cat and picks.
func resumedOnEngine(t *testing.T, cat config.Engines, picks *config.LayerEngine) *run {
	t.Helper()
	r := runOnEngine(t, craftAgent(config.Crafts{}), cat, picks)
	r.spec.Resumes, r.spec.PreviousRun = "run-paused", "run-paused"
	return r
}

// TestResumeOnARemovedEngineEndsConfigInvalid: the paused task names the
// engine, so the resume carries the name and ends on it, naming it.
func TestResumeOnARemovedEngineEndsConfigInvalid(t *testing.T) {
	r := resumedOnEngine(t, config.Engines{"V9": coderEngine()["V8"]}, &config.LayerEngine{Default: "V9"})
	r.spec.Engine = "V8"

	err := r.resolvePolicy(context.Background(), r.cfg)
	if err == nil {
		t.Fatal("a resume whose task names a removed engine was not refused")
	}
	if r.rec.Status != runstore.StatusInfraError || r.rec.Outcome != runstore.OutcomeNone || r.rec.FailureClass != failure.ConfigInvalid {
		t.Errorf("the record ended %q/%q/%q, want infra_error/none/config_invalid", r.rec.Status, r.rec.Outcome, r.rec.FailureClass)
	}
	if !strings.Contains(r.rec.Reason, `"V8"`) || !strings.Contains(err.Error(), `"V8"`) {
		t.Errorf("the refusal %q and the record's reason %q do not both name the engine", err.Error(), r.rec.Reason)
	}
	if r.rec.Engine != nil {
		t.Errorf("the record carries the engine %+v for a run that resolved none", r.rec.Engine)
	}
}

// TestResumeAfterARemovalResolvesAgain: the paused run's engine came from a
// pick, so its task names none and the resume runs what the node resolves now:
// the pick's new engine, or none where the node no longer picks.
func TestResumeAfterARemovalResolvesAgain(t *testing.T) {
	r := resumedOnEngine(t, config.Engines{"V9": coderEngine()["V8"]}, &config.LayerEngine{Default: "V9"})
	bootstrap(t, r)
	if r.rec.Engine == nil || r.rec.Engine.Name != "V9" || r.rec.Engine.From != string(engine.FromProject) {
		t.Errorf("the resume's record carries the engine %+v, want V9 from the project's default", r.rec.Engine)
	}

	none := resumedOnEngine(t, nil, nil)
	bootstrap(t, none)
	if none.rec.Engine != nil || none.rec.FailureClass != "" {
		t.Errorf("a resume over a node with no engine left ran on %+v and ended %q, want no engine and no failure", none.rec.Engine, none.rec.FailureClass)
	}
}
