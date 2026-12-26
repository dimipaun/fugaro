package runner

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/modelprice"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// priceReadLimit bounds all of a run's price reads together: prices are a
// preference, so they may not hold a run. A var for the tests.
var priceReadLimit = 5 * time.Second

// chooseModels settles which model of its list each craft runs
// (docs/craft-model-lists/reconciliation.md). It makes one choice per distinct
// list and writes it into both memoized answers, the resolved crafts and the
// engine's lineup, because the review levels are written from each of them. No
// failure here ends a run: it falls back to the list's first model.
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
	chosen := make(map[config.ModelList]string, len(lists))
	r.rec.ModelChoices = map[string]runstore.ModelChoice{}
	for _, l := range lists {
		c, err := r.chooseFrom(priceCtx, l.IDs(), sharing[l], earlier)
		chosen[l] = c.Model
		for _, name := range sharing[l] {
			r.rec.ModelChoices[name] = c
			e := crafts[name]
			e.Model = c.Model
			crafts[name] = e
		}
		attrs := []any{"crafts", strings.Join(sharing[l], ", "), "model", c.Model, "reason", c.Reason}
		if err != nil {
			r.d.Log.Warn("model prices could not be read: using the list's first model",
				append(attrs, "err", safetext.Screen(r.redact(err.Error())))...)
			continue
		}
		r.d.Log.Info("chose a model from the list", attrs...)
	}
	eng := &r.pools.eng.crafts
	for _, c := range []*config.Craft{&eng.Coder, &eng.Review, &eng.SeniorReview, &eng.SecurityReview, &eng.MergeJudge, &eng.TestSelector} {
		if m, ok := chosen[c.Models]; ok {
			c.Model = m
		}
	}
}

// chooseFrom is the choice among ids, which the named crafts share: the earlier
// run's model while it is listed, else the cheapest, else the first. The error
// is why prices could not be read.
func (r *run) chooseFrom(ctx context.Context, ids, crafts []string, earlier *runstore.Record) (runstore.ModelChoice, error) {
	c := runstore.ModelChoice{Model: ids[0], Candidates: make([]runstore.ModelCandidate, len(ids))}
	for i, id := range ids {
		c.Candidates[i].Model = id
	}
	for _, name := range crafts {
		// The earlier record is data a job wrote: it may only pick from the list.
		if i := slices.Index(ids, earlierModel(earlier, name)); i >= 0 {
			c.Model, c.Reason = ids[i], runstore.ChoiceKept
			return c, nil
		}
	}
	usd, err := r.estimateModels(ctx, ids)
	if err != nil {
		c.Reason = runstore.ChoicePricesUnread
		return c, err
	}
	c.Reason = runstore.ChoiceCheapest
	for i, id := range ids {
		v := usd[id]
		c.Candidates[i].USD = &v
		if v < usd[c.Model] {
			c.Model = id
		}
	}
	return c, nil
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
