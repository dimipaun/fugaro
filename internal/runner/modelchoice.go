package runner

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/craft"
	"github.com/dimipaun/fugaro/internal/modelprice"
	"github.com/dimipaun/fugaro/internal/policy"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// priceReadLimit bounds all of a run's price reads together: prices are a
// preference, so they may not hold a run. A var for the tests.
var priceReadLimit = 5 * time.Second

// modelPick is one choice and the crafts it is for.
type modelPick struct {
	crafts []string
	choice runstore.ModelChoice
	// leftOut is the first-line review's model, which this choice skipped.
	leftOut string
	// unread is why prices could not be read, nil where they were or were not
	// needed.
	unread error
}

// chooseModels settles which model of its list each craft runs
// (docs/craft-model-lists/reconciliation.md). It makes one choice per distinct
// list and writes it into both memoized answers, the resolved crafts and the
// engine's lineup, because the review levels are written from each of them.
// The senior review then chooses again where it landed on the first-line
// review's model. No failure here ends a run: it falls back to the first model.
func (r *run) chooseModels(ctx context.Context) {
	crafts := r.stageCrafts(ctx)
	var lists []config.ModelList
	sharing := map[config.ModelList][]string{}
	for _, name := range config.CraftNames {
		l := crafts[name].Models
		if l == "" {
			continue
		}
		if sharing[l] == nil {
			lists = append(lists, l)
		}
		sharing[l] = append(sharing[l], name)
	}
	if len(lists) == 0 {
		return
	}

	earlier := r.earlierRecord(ctx)
	priceCtx, cancel := context.WithTimeout(ctx, priceReadLimit)
	defer cancel()
	// Each list's prices are read once at most, and only when a choice needs them.
	prices := map[config.ModelList]func() (map[string]float64, error){}
	var picks []modelPick
	for _, l := range lists {
		prices[l] = sync.OnceValues(func() (map[string]float64, error) { return r.estimateModels(priceCtx, l.IDs()) })
		p := pickModel(prices[l], l.IDs(), l.IDs(), sharing[l], earlier)
		r.writePick(crafts, p)
		picks = append(picks, p)
	}

	in := r.craftLevelInputs()
	in.Floor = r.policy.ReviewFloorFor(in.Mode, r.layersRigor)
	if again, left := SeniorReviewLeft(in, crafts, r.pools.eng.crafts, r.levelRuns); len(again) > 0 {
		senior := crafts[config.CraftSeniorReview]
		p := pickModel(prices[senior.Models], senior.Models.IDs(), left, again, earlier)
		p.leftOut = senior.Model
		r.writePick(crafts, p)
		for i := range picks {
			picks[i].crafts = slices.DeleteFunc(picks[i].crafts, func(n string) bool { return slices.Contains(again, n) })
		}
		picks = append(picks, p)
	}

	r.rec.ModelChoices = map[string]runstore.ModelChoice{}
	for _, p := range picks {
		if len(p.crafts) == 0 {
			continue
		}
		for _, name := range p.crafts {
			r.rec.ModelChoices[name] = p.choice
		}
		attrs := []any{"crafts", strings.Join(p.crafts, ", "), "model", p.choice.Model, "reason", p.choice.Reason}
		if p.leftOut != "" {
			attrs = append(attrs, "left_to_first_line_review", p.leftOut)
		}
		if p.unread != nil {
			r.d.Log.Warn("model prices could not be read: using the first model",
				append(attrs, "err", safetext.Screen(r.redact(p.unread.Error())))...)
			continue
		}
		r.d.Log.Info("chose a model from the list", attrs...)
	}
}

// writePick puts p's model where its crafts' models are read from.
func (r *run) writePick(crafts map[string]craft.Effective, p modelPick) {
	eng := &r.pools.eng.crafts
	lineup := map[string]*config.Craft{
		config.CraftCoder: &eng.Coder, config.CraftReview: &eng.Review, config.CraftSeniorReview: &eng.SeniorReview,
		config.CraftSecurityReview: &eng.SecurityReview, config.CraftMergeJudge: &eng.MergeJudge, config.CraftTestSelector: &eng.TestSelector,
	}
	for _, name := range p.crafts {
		e := crafts[name]
		e.Model = p.choice.Model
		crafts[name] = e
		// A lineup craft with no list has no model of its own either: the craft
		// took this one from a layer below the engine.
		if c := lineup[name]; c.Models != "" {
			c.Model = p.choice.Model
		}
	}
}

// pickModel is the choice among from, the models of the list ids that the named
// crafts may run: the earlier run's while it is among them, else the cheapest,
// else the first.
func pickModel(prices func() (map[string]float64, error), ids, from, crafts []string, earlier *runstore.Record) modelPick {
	candidates := make([]runstore.ModelCandidate, len(ids))
	for i, id := range ids {
		candidates[i].Model = id
	}
	pick := func(model, reason string, unread error) modelPick {
		return modelPick{crafts: slices.Clone(crafts), unread: unread,
			choice: runstore.ModelChoice{Model: model, Reason: reason, Candidates: candidates}}
	}
	for _, name := range crafts {
		// The earlier record is data a job wrote: it may only pick from the list.
		if i := slices.Index(from, earlierModel(earlier, name)); i >= 0 {
			return pick(from[i], runstore.ChoiceKept, nil)
		}
	}
	usd, err := prices()
	if err != nil {
		return pick(from[0], runstore.ChoicePricesUnread, err)
	}
	for i, id := range ids {
		v := usd[id]
		candidates[i].USD = &v
	}
	cheapest := from[0]
	for _, id := range from {
		if usd[id] < usd[cheapest] {
			cheapest = id
		}
	}
	return pick(cheapest, runstore.ChoiceCheapest, nil)
}

// SeniorReviewLeft answers the owner's rule that the first-line review picks
// first and the senior review from what is left (D5345). Where levels 1 and 2
// both run and the senior review's model is the one level 1 runs, it is the
// crafts that choose again, which are the senior review and a security review
// on the same list, and the models of that list left to them. It is nil where
// nothing collides, and where nothing is left: the level guard then refuses.
// A launch asks it too, before a task is written.
//
// runs is the model a level's calls go out on where its slot names model, nil
// where the caller has no answer but model itself.
func SeniorReviewLeft(in config.LevelInputs, crafts map[string]craft.Effective, eng config.Crafts, runs func(policy.Level, string) string) (again, left []string) {
	senior := crafts[config.CraftSeniorReview]
	if senior.Models == "" {
		return nil, nil
	}
	// The run's own craft writes, on a copy: they decide what level 1 runs.
	cfg := *in.Config
	for _, l := range []policy.Level{policy.LevelL1, policy.LevelL2, policy.LevelL3} {
		if b := cfgLevelBlockFor(&cfg, l); *b != nil {
			own := **b
			*b = &own
		}
	}
	in.Config, in.CraftModels = &cfg, nil
	WriteCraftRoles(&cfg, crafts, in.Recipe)
	running := CraftLevelsRunning(in)
	WriteCraftLevels(&cfg, crafts, running)
	WriteEngineLevels(&cfg, eng, running)
	levels, err := config.ResolveLevelsUnguarded(in)
	if err != nil || !levels.L1.On || !levels.L2.On || levels.L1.Model == "" {
		return nil, nil
	}
	if runs == nil {
		runs = func(_ policy.Level, model string) string { return model }
	}
	first := runs(policy.LevelL1, levels.L1.Model)
	taken := func(id string) bool { return runs(policy.LevelL2, id) == first }
	if !taken(senior.Model) {
		return nil, nil
	}
	left = slices.DeleteFunc(senior.Models.IDs(), taken)
	if len(left) == 0 {
		return nil, nil
	}
	again = []string{config.CraftSeniorReview}
	if crafts[config.CraftSecurityReview].Models == senior.Models {
		again = append(again, config.CraftSecurityReview)
	}
	return again, left
}

// levelRuns is the model a level's calls go out on once applyRouting and
// applyVision, which run after the choice, have moved the level's slot.
func (r *run) levelRuns(level policy.Level, model string) string {
	model = r.routedAs(model)
	if vision := r.cfg.Agent.VisionModel(); level == policy.LevelL1 && vision != "" && r.coderReadsAnImage() {
		return r.imageModel(model, r.routedAs(vision))
	}
	return model
}

// routedAs is model as applyRouting will write it. A switch that cannot be
// carried out changes nothing here: applyRouting refuses it.
func (r *run) routedAs(model string) string {
	b := r.routingSwitch()
	if b == nil || RoutingInertReason(b.Claude, r.modelAuth(), r.gatewayOn(), envLookup(r.d.Env, "ANTHROPIC_API_KEY") != "") != RoutingActs {
		return model
	}
	if _, sent, ok := config.RoutingClaudeFor(b.Claude, model, r.modelProviders()); ok {
		return sent
	}
	return model
}

// estimateModels is what a typical run costs on each model, at the prices of
// the provider that serves it.
func (r *run) estimateModels(ctx context.Context, ids []string) (map[string]float64, error) {
	providers := r.modelProviders()
	served := map[string][]string{}
	for _, id := range ids {
		name, p, ok := config.ProviderFor(providers, id)
		if !ok || !config.CatalogEligible(p.BaseURL) {
			return nil, fmt.Errorf("no OpenRouter provider serves %s", id)
		}
		served[name] = append(served[name], id)
	}
	out := make(map[string]float64, len(ids))
	for _, name := range slices.Sorted(maps.Keys(served)) {
		p := providers[name]
		// A plain client: the read is public and carries no credential.
		usd, err := modelprice.Estimate(ctx, &http.Client{}, modelprice.Route{
			BaseURL: p.BaseURL, RequireZDR: p.RequireZDROn(), FeePct: p.RouteFeePct,
		}, served[name])
		if err != nil {
			return nil, err
		}
		maps.Copy(out, usd)
	}
	return out, nil
}

// earlierRecord is the record of the run this one resumes or follows, nil for
// none and for one that cannot be read.
func (r *run) earlierRecord(ctx context.Context) *runstore.Record {
	id := r.spec.Resumes
	if id == "" {
		id = r.spec.PreviousRun
	}
	if id == "" {
		return nil
	}
	rec, err := r.d.Store.Sibling(id).ReadRecord(ctx)
	if err != nil {
		r.d.Log.Warn("the earlier run's record could not be read: choosing models again",
			"previous_run", id, "err", safetext.Screen(r.redact(err.Error())))
		return nil
	}
	return rec
}

// earlierModel is the model rec says the craft ran: its recorded choice, else
// its last stage's model, which is all a record without choices has.
func earlierModel(rec *runstore.Record, craft string) string {
	if rec == nil {
		return ""
	}
	if c, ok := rec.ModelChoices[craft]; ok {
		return c.Model
	}
	for _, st := range slices.Backward(rec.Stages) {
		if st.Model != "" && stageCraft(st.Name) == craft {
			return st.Model
		}
	}
	return ""
}
