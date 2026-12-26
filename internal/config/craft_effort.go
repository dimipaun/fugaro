package config

import (
	"fmt"
	"strings"
)

// effortValueProblem is the one rule a craft's effort value is held to, at the
// key that wrote it: one of Efforts.
func effortValueProblem(path, effort string) []Problem {
	if effort == "" || ValidEffort(effort) {
		return nil
	}
	return []Problem{{Path: path, Message: fmt.Sprintf("%q must be one of %s", effort, strings.Join(Efforts, ", "))}}
}

// CraftEffortProblems judges the efforts the local config writes on its crafts
// and its engines' crafts against the providers it names: an effort on a
// craft whose own model a provider serves is refused, because that stage runs
// with thinking off and the effort would look applied and do nothing; one on a
// model that takes none is a warning. Only the craft's own model is judged: an
// inherited one is dropped where the stage runs (EffortVars). A bad value on an
// engine craft is ValidateEngines's, so it is not reported twice.
func CraftEffortProblems(crafts Crafts, engines Engines, providers map[string]ModelProvider) (errs, warns []Problem) {
	judge := func(path string, c Craft, valued bool) {
		if c.Effort == "" {
			return
		}
		if bad := effortValueProblem(path+".effort", c.Effort); bad != nil {
			if valued {
				errs = append(errs, bad...)
			}
			return
		}
		if c.Model == "" {
			return
		}
		if name, _, ok := ProviderFor(providers, c.Model); ok {
			errs = append(errs, Problem{Path: path + ".effort", Message: fmt.Sprintf("refused: provider %s serves %s with no thinking, so an effort does nothing: drop it", showKey(name), showKey(c.Model))})
		} else if effortIgnored(c.Model) {
			warns = append(warns, Problem{Path: path + ".effort", Message: fmt.Sprintf("does nothing: %s takes no effort", showKey(c.Model))})
		}
	}
	for _, name := range CraftNames {
		judge("crafts."+name, crafts.Of(name), true)
	}
	for _, en := range sortedKeys(engines) {
		for _, cn := range sortedKeys(engines[en].Crafts) {
			judge("engines."+showKey(en)+".crafts."+showKey(cn), engines[en].Crafts[cn], false)
		}
	}
	return errs, warns
}
