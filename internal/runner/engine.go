package runner

import (
	"context"
	"errors"
	"fmt"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/craft"
	"github.com/dimipaun/fugaro/internal/engine"
	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/runstore"
)

// The runner runs the engine a run resolved (docs/engines/spec.md as amended by
// its reconciliation, plan task T5; D4125, D4130, D4136).
//
// An engine is a named block of craft models defined once in the local config
// (D4120). The task carries the name alone (task.Spec.Engine) and the run
// resolves it against the published policy node and never the layer the task
// carries (D4130): an edited local layer file cannot put a model into a run.
//
// It is the rung just below the task's grade (D4125), so it beats every project
// model key — a level's own model included — and only the grade wins over it.
// The write reaches the run the way a craft's does (D1661): into the slots the
// run already reads, so the pins, the gateway's allow-list, the cost row and the
// record all name one model. The engine's role models are written together with
// the crafts' — it is the narrowest craft layer (engineLayer) — and its level
// models are written into the levels that run, overwriting a level's own model
// (WriteEngineLevels), which WriteCraftLevels cannot do since a craft yields to
// a level and the engine does not.

// engineLayerSource names the layer the engine's models are resolved from, in
// the words a reader of craft.Effective.ModelFrom meets: "engine V8". It is the
// narrowest layer of a run that resolved one, above the repository's own crafts
// and the published node's.
const engineLayerSource = "engine"

// engineRead memoizes one run's engine resolution: the published node cannot
// change under the run, and a resolution reads it once. The error is the
// node's failed read or the refusal a name the node lacks raises, kept so applyEngine answers the same
// thing however often it is asked.
type engineRead struct {
	done   bool
	res    engine.Resolved
	crafts config.Crafts
	err    error
}

// engineConfig is the engine configuration of this run (engine.Config, D4130):
// the catalog and the project's own picks, read from the published policy node
// and never from the layer the task carries. A run with no node, or a project
// that publishes no catalog, is the empty configuration — resolution answers no
// engine, and the run behaves exactly as it did before engines existed. A node
// the run could not read is neither: the read's error is answered, so a task's
// engine is not refused as "not published" over a failed read.
func (r *run) engineConfig(ctx context.Context) (engine.Config, error) {
	p, found, err := r.projectPolicy(ctx)
	if err != nil {
		return engine.Config{}, err
	}
	if !found || p == nil {
		return engine.Config{}, nil
	}
	cfg := engine.Config{Catalog: p.Engines}
	if p.Engine != nil {
		cfg.Project = p.Engine.Default
		cfg.ProjectRepos = p.Engine.Repos
		cfg.ProjectAreas = p.Engine.Areas
	}
	return cfg, nil
}

// resolveEngine is the run's one engine resolution: engine.Resolve over the
// published node's catalog, the repository, the paths the task declared and the
// name the task carries. It is memoized, and the error it answers is the
// node's failed read or the refusal a name the node lacks raises — read by applyEngine, and ignored by
// every other reader, which reads the lineup alone (a name the node lacks
// yields the empty one).
func (r *run) resolveEngine(ctx context.Context) (engine.Resolved, config.Crafts, error) {
	c := &r.pools.eng
	if c.done {
		return c.res, c.crafts, c.err
	}
	c.done = true
	cfg, err := r.engineConfig(ctx)
	if err != nil {
		c.err = err
		return engine.Resolved{}, config.Crafts{}, err
	}
	res, crafts := engine.Resolve(cfg, engine.Request{
		Engine: r.spec.Engine,
		// A follow-up's name was carried from the pull request's latest run
		// rather than typed on this run (D4129), the same predicate rigor's
		// carried mode uses: both are the launch keeping the record's answer.
		Carried: r.spec.RigorCarried(),
		Repo:    r.spec.Repo,
		Paths:   r.spec.Paths,
	})
	if r.spec.Engine != "" {
		if _, ok := cfg.Catalog[r.spec.Engine]; !ok {
			// The name the task carries is the caller's, so resolution reports it
			// whether or not the node's catalog holds it and the runner refuses
			// an unknown one here (engine.resolveName, D4130): the launcher
			// refuses one before it writes a task (T4), and a run that meets one
			// anyway — a hand-written task, an engine retired from the catalog
			// since the launch, or a node that publishes no catalog at all —
			// ends here rather than running the project's own choice under a name
			// it does not carry. The class is config_invalid: what is refused is
			// the run's resolved configuration, a known field with a bad value,
			// before any stage could start.
			c.err = fmt.Errorf("engine %q is not published: add it with `fugaro engines set`, then `fugaro update`", r.spec.Engine)
			return res, crafts, c.err
		}
	}
	c.res, c.crafts = res, crafts
	return res, crafts, nil
}

// engineLineup is the resolved engine's lineup, the empty crafts for a run that
// resolved none.
func (r *run) engineLineup(ctx context.Context) config.Crafts {
	_, crafts, _ := r.resolveEngine(ctx)
	return crafts
}

// engineLayer is the engine as a craft layer: the narrowest layer of a run that
// resolved one, carrying the engine's models and the name a reader meets them
// under. A run that resolved none is the zero layer, which craftLayers drops.
func engineLayer(res engine.Resolved, crafts config.Crafts) craft.Layer {
	if res.Name == "" {
		return craft.Layer{}
	}
	return craft.Layer{Name: engineLayerSource + " " + res.Name, Crafts: crafts}
}

// applyEngine resolves the run's engine from the published node and records it
// (D4126): the name and rank the node's catalog gave, and the lineup the crafts
// resolve from. It runs first among the rewrites resolvePolicy performs, before
// applyCrafts, because the engine is the narrowest craft layer (D4125): the role
// models the crafts write are the engine's where it names one, and its level
// models are written into the running levels after (WriteEngineLevels).
//
// A name the node lacks ends the run here, with one line naming it and the
// class a known field with a bad value carries (D4130): the record is ended as
// the bootstrap fallback would end it for a configuration refusal — infra_error
// with outcome none and the class config_invalid — so the run shows failed and
// carries no pull request, and the ending is written here rather than left to
// the fallback so that the refusal is a property of this call.
//
// A challenger arm is refused when the engine names the coder model, as
// applyCrafts refuses a craft's (D4136, D555): an arm is compared by the coder
// model it names, so an engine that names one is a second answer to the
// question the arm exists to ask, and letting it win would leave the record and
// the champion's own coder — read off the configuration before the engine
// resolves — naming another model.
func (r *run) applyEngine(ctx context.Context) error {
	res, crafts, err := r.resolveEngine(ctx)
	if err != nil {
		reason := r.redact(err.Error())
		r.recordEnd(runstore.StatusInfraError, runstore.OutcomeNone, failure.ConfigInvalid, reason)
		r.d.Log.Warn("the engine could not be resolved", "reason", reason)
		return errors.New(reason)
	}
	if res.Name == "" {
		return nil
	}
	if r.shadow {
		if m := crafts.Coder.Model; m != "" {
			return r.refuseArm(fmt.Sprintf("this task is a challenger arm and the engine %q names the coder model %q: an arm is compared by the coder model it names, so launch it on an engine whose coder sets no model, or without the ab: block", res.Name, m))
		}
	}
	r.rec.Engine = &runstore.EngineRecord{Name: res.Name, From: string(res.From), Area: res.Area}
	return nil
}

// WriteEngineLevels writes the engine's review-level models into the levels the
// run runs, overwriting a level's own model (D4125, D4136): the engine is the
// rung above a level's own model, so it decides the model of a level that runs
// even where a layer wrote one.
//
// It is deliberately not WriteCraftLevels: a craft decides a level's model only
// where the level wrote none (D1660), while the engine is the rung above the
// level and overwrites it. It is the second half of the engine's write, after
// the role models the crafts wrote (WriteCraftRoles) and after
// craftLevelsRunning settled which levels run — the levels are asked once, and
// the engine writes only into the ones that run, so it never turns a level on
// (F14).
func WriteEngineLevels(cfg *config.Config, eng config.Crafts, running map[policy.Level]bool) {
	for _, stage := range []string{"review_first", "review", stageAdversarial} {
		level, ok := stageLevel(stage)
		if !ok || !running[level] {
			continue
		}
		name := stageCraft(stage)
		if name == "" {
			continue
		}
		if m := eng.Of(name).Model; m != "" {
			setCfgLevelModel(cfg, level, m)
		}
	}
}
