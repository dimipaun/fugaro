package config

import (
	"fmt"
	"slices"
	"strings"
)

// eachCraft calls f on every craft of c, then of each engine, with its path. A
// change f makes to an engine's craft is kept, and one it empties is dropped.
func eachCraft(c *Crafts, e Engines, f func(path string, cr *Craft)) {
	at := map[string]*Craft{
		CraftCoder: &c.Coder, CraftReview: &c.Review, CraftSeniorReview: &c.SeniorReview,
		CraftSecurityReview: &c.SecurityReview, CraftMergeJudge: &c.MergeJudge, CraftTestSelector: &c.TestSelector,
	}
	for _, name := range CraftNames {
		f("crafts."+name, at[name])
	}
	for _, en := range sortedKeys(e) {
		crafts := e[en].Crafts
		for _, cn := range sortedKeys(crafts) {
			cr := crafts[cn]
			f("engines."+showKey(en)+".crafts."+showKey(cn), &cr)
			switch cr {
			case crafts[cn]:
			case Craft{}:
				delete(crafts, cn)
			default:
				crafts[cn] = cr
			}
		}
	}
}

// startsWith reports whether model is the list's first.
func (l ModelList) startsWith(model string) bool {
	ids := l.IDs()
	return len(ids) > 0 && ids[0] == model
}

// CraftModelBesideModels refuses a craft that writes both keys. It is asked of
// the file as written only: FillCraftModels sets both.
func CraftModelBesideModels(c Crafts, e Engines) []Problem {
	var ps []Problem
	eachCraft(&c, e, func(path string, cr *Craft) {
		if cr.Model != "" && cr.Models != "" {
			ps = append(ps, Problem{Path: path + ".model", Message: "stands beside models: keep one of the two"})
		}
	})
	return ps
}

// FillCraftModels sets the model of every craft that has a list to its first.
func FillCraftModels(c *Crafts, e Engines) {
	eachCraft(c, e, func(_ string, cr *Craft) {
		if ids := cr.Models.IDs(); len(ids) > 0 {
			cr.Model = ids[0]
		}
	})
}

// ValidateCraftModels reports every rule a craft's model list breaks, at the
// list's own key. A model beside it is accepted when it is the list's first,
// which is what FillCraftModels leaves.
func ValidateCraftModels(c Crafts, e Engines, providers map[string]ModelProvider) []Problem {
	var ps []Problem
	eachCraft(&c, e, func(path string, cr *Craft) {
		if cr.Models == "" {
			return
		}
		if cr.Model != "" && !cr.Models.startsWith(cr.Model) {
			ps = append(ps, Problem{Path: path + ".model", Message: "is not the first of models: drop it"})
		}
		ids := cr.Models.IDs()
		if len(ids) < 2 {
			ps = append(ps, Problem{Path: path + ".models", Message: "a list needs two models or more: for one, write model"})
		}
		for i, id := range ids {
			if msg := listedModelProblem(id, ids[:i], providers); msg != "" {
				ps = append(ps, Problem{Path: fmt.Sprintf("%s.models[%d]", path, i), Message: msg})
			}
		}
	})
	return ps
}

// listedModelProblem is the first rule one listed model breaks, "" for none.
func listedModelProblem(id string, before []string, providers map[string]ModelProvider) string {
	if id == "" {
		return "is empty: name a model, or drop it"
	}
	if strings.Contains(id, ",") {
		return "must not contain a comma: write each model as its own entry"
	}
	if msg := ModelIDProblem(id); msg != "" {
		return msg
	}
	if slices.Contains(before, id) {
		return "repeats a model of the list: drop it"
	}
	if _, p, ok := ProviderFor(providers, id); !ok || !CatalogEligible(p.BaseURL) {
		return "no OpenRouter provider serves it: add it to one's models, or drop it"
	}
	return ""
}

// DropStrayModels drops every list whose first is not the model beside it, and
// reports each: a published list always travels with its model.
func DropStrayModels(c *Crafts, e Engines) []Problem {
	var ps []Problem
	eachCraft(c, e, func(path string, cr *Craft) {
		if cr.Models != "" && !cr.Models.startsWith(cr.Model) {
			ps = append(ps, Problem{Path: path + ".models", Message: "does not start with the craft's model"})
			cr.Models = ""
		}
	})
	return ps
}
