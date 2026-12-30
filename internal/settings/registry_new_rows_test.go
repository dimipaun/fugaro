package settings

import (
	"reflect"
	"strings"
	"testing"

	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// registryFieldExemptions are the config fields a walk of the Go types finds and
// the registry deliberately has no row for, each with why. A row is what the
// read prints and what the write refuses against, so a field left out is a key
// nobody can read or write, and the reason has to be one of two: no key of that
// spelling exists, because the loader refuses it in every layer that could state
// it, or the key belongs to a command outside the settings surface, which the
// settings registry neither reads nor writes.
const effortIgnored = "a craft's effort is the local config's alone (D4643): a repository's or a layer's is dropped with a note, so the key a person sets is crafts.<craft>.effort"

const maxOutputIgnored = "a craft's output limit is the local config's alone (D4923), so the key a person sets is crafts.<craft>.max_output_tokens"

const modelsIgnored = "a craft's model list is the local config's alone: a repository's or a layer's is dropped with a note, so the key a person sets is crafts.<craft>.models"

// skillNotRead is R2's refusal of a skill list on the two crafts that make one
// narrow call: the merge judge's one verdict, the test selector's one pick. The
// key has no row in either file, the way `effort` has none.
const skillNotRead = "a craft that makes one narrow call refuses a skill list (R2 of docs/craft-skills)"

// skillLocalOnly is why the local config's own craft keys are excused: skills
// are the project layer's and the repository's, and this machine's config
// refuses the key rather than dropping it in silence (A2).
const skillLocalOnly = "the local config refuses it: skills are the project layer's and the repository's (agent.crafts.<craft>.skills)"

var registryFieldExemptions = map[string]string{
	"local_runs.repos":                                              "written one repository at a time: the row is local_runs.repos.*",
	"layer.templates.*.commands.preflight":                          "a template may not set it (a repository's list would replace it); the project's own list is the top-level preflight",
	"ab.challengers":                                                "the project layer's alone (validateRepoAB refuses every leaf but rate in a repository's file), so the key a person can set is layer.ab.challengers and no repository has this one",
	"ab.exchange_rate":                                              "the project layer's alone (validateRepoAB), so the key a person can set is layer.ab.exchange_rate",
	"ab.judge_model":                                                "the project layer's alone (validateRepoAB), so the key a person can set is layer.ab.judge_model",
	"ab.max_pairs_per_day":                                          "the project layer's alone (validateRepoAB), so the key a person can set is layer.ab.max_pairs_per_day",
	"ab.repos":                                                      "the project layer's alone (validateRepoAB refuses it in a repository's file, D3297), so the key a person can set is layer.ab.repos",
	"agent.crafts.coder.effort":                                     effortIgnored,
	"agent.crafts.review.effort":                                    effortIgnored,
	"agent.crafts.senior-review.effort":                             effortIgnored,
	"agent.crafts.security-review.effort":                           effortIgnored,
	"agent.crafts.merge-judge.effort":                               effortIgnored,
	"agent.crafts.test-selector.effort":                             effortIgnored,
	"layer.defaults.agent.crafts.coder.effort":                      effortIgnored,
	"layer.defaults.agent.crafts.review.effort":                     effortIgnored,
	"layer.defaults.agent.crafts.senior-review.effort":              effortIgnored,
	"layer.defaults.agent.crafts.security-review.effort":            effortIgnored,
	"layer.defaults.agent.crafts.merge-judge.effort":                effortIgnored,
	"layer.defaults.agent.crafts.test-selector.effort":              effortIgnored,
	"agent.crafts.coder.max_output_tokens":                          maxOutputIgnored,
	"agent.crafts.review.max_output_tokens":                         maxOutputIgnored,
	"agent.crafts.senior-review.max_output_tokens":                  maxOutputIgnored,
	"agent.crafts.security-review.max_output_tokens":                maxOutputIgnored,
	"agent.crafts.merge-judge.max_output_tokens":                    maxOutputIgnored,
	"agent.crafts.test-selector.max_output_tokens":                  maxOutputIgnored,
	"layer.defaults.agent.crafts.coder.max_output_tokens":           maxOutputIgnored,
	"layer.defaults.agent.crafts.review.max_output_tokens":          maxOutputIgnored,
	"layer.defaults.agent.crafts.senior-review.max_output_tokens":   maxOutputIgnored,
	"layer.defaults.agent.crafts.security-review.max_output_tokens": maxOutputIgnored,
	"layer.defaults.agent.crafts.merge-judge.max_output_tokens":     maxOutputIgnored,
	"layer.defaults.agent.crafts.test-selector.max_output_tokens":   maxOutputIgnored,
	"agent.crafts.coder.models":                                     modelsIgnored,
	"agent.crafts.review.models":                                    modelsIgnored,
	"agent.crafts.senior-review.models":                             modelsIgnored,
	"agent.crafts.security-review.models":                           modelsIgnored,
	"agent.crafts.merge-judge.models":                               modelsIgnored,
	"agent.crafts.test-selector.models":                             modelsIgnored,
	"layer.defaults.agent.crafts.coder.models":                      modelsIgnored,
	"layer.defaults.agent.crafts.review.models":                     modelsIgnored,
	"layer.defaults.agent.crafts.senior-review.models":              modelsIgnored,
	"layer.defaults.agent.crafts.security-review.models":            modelsIgnored,
	"layer.defaults.agent.crafts.merge-judge.models":                modelsIgnored,
	"layer.defaults.agent.crafts.test-selector.models":              modelsIgnored,
	"agent.crafts.merge-judge.skills":                               skillNotRead,
	"agent.crafts.test-selector.skills":                             skillNotRead,
	"layer.defaults.agent.crafts.merge-judge.skills":                skillNotRead,
	"layer.defaults.agent.crafts.test-selector.skills":              skillNotRead,
	"crafts.coder.skills":                                           skillLocalOnly,
	"crafts.review.skills":                                          skillLocalOnly,
	"crafts.senior-review.skills":                                   skillLocalOnly,
	"crafts.security-review.skills":                                 skillLocalOnly,
	"crafts.merge-judge.skills":                                     skillLocalOnly,
	"crafts.test-selector.skills":                                   skillLocalOnly,
	"engines.*.crafts.*.skills":                                     skillLocalOnly,
	"engines.*.crafts.*.max_output_tokens":                          "an engine's craft output limit is dropped (D4928)",
	"workflows.*.image_name":                                        "the image catalog's key: `fugaro image promote` wrote it into the checkout's fugaro.yaml, and it is gone with the per-repository image commands (job-model IM5), so no settings command reads or writes it — the configuration audit's C-not-S list carries it for that reason, and R1's row list does not name it",
}

// registryHasAnAncestorRow is the registry's own rule for the leaves inside a
// block it names: `governance.tiers.*` is the row the read answers and the write
// lands on for `governance.tiers.conformance.max_usd`, and ScopeOf resolves a
// path the same way. The walk yields those leaves because it reads the Go
// structs one field at a time, so a leaf whose key the registry states as part
// of a block is covered and not a gap.
func registryHasAnAncestorRow(have map[string]bool, path string) bool {
	for key := range have {
		if strings.HasPrefix(path, key+".") {
			return true
		}
	}
	return false
}

// TestRegistryHasARowForEveryRealConfigField is R1's completeness guard on the
// three documents' own Go types (docs/config-ownership/implementation-plan.md
// §3 R1): every leaf a struct can write is a key the read answers for and the
// write refuses against. It is the walk TestRegistryCoversEveryConfigField makes
// of the project layer and the local config, extended to `config.Config` — the
// repository's `fugaro.yaml`, which that test reached only through config.Scopes,
// so a field the struct carries and that table does not was a key the read
// omitted in silence. It fails on repo `ab.rate` before R1 adds the row, and on
// `workflows.*.needs` beside it.
//
// A walk of the types is the sharper half of the pair: config.Scopes is a table a
// person keeps in step, and a field added to a struct is a key the file accepts
// whether or not anyone remembers. The walk reads the yaml tags, so a field the
// file cannot spell (a `yaml:"-"` or an untagged one) is no key and is skipped.
func TestRegistryHasARowForEveryRealConfigField(t *testing.T) {
	have := map[string]bool{}
	for _, r := range Rows() {
		have[r.Key] = true
	}
	for _, doc := range []struct {
		name  string
		paths []string
	}{
		{"fugaro.yaml (config.Config)", yamlPaths(reflect.TypeOf(config.Config{}), "")},
		{"the project layer (config.ProjectRepos)", yamlPaths(reflect.TypeOf(config.ProjectRepos{}), "layer")},
		{"the local config (localcfg.Config)", yamlPaths(reflect.TypeOf(localcfg.Config{}), "")},
	} {
		for _, path := range doc.paths {
			if have[path] || registryHasAnAncestorRow(have, path) {
				continue
			}
			if _, ok := registryFieldExemptions[path]; ok {
				continue
			}
			t.Errorf("%s: %s is a field the document carries and the registry has no row for, so the read omits the key and the write refuses a spelling the file accepts", doc.name, path)
		}
	}
	// The exemption list only shrinks, and an entry that names a key the registry
	// now holds is not an exemption at all: the row exists, so the reason beside
	// it is a sentence about a spelling nobody needed excused.
	for key, why := range registryFieldExemptions {
		if have[key] {
			t.Errorf("%s: the registry has a row for it, so the exemption (%s) is stale", key, why)
		}
	}
}

// The repos file carries no engines (D5097): no row names a layer's, so
// `fugaro settings set layer.defaults.engine.default` is not a known key.
func TestRegistryHoldsNoLayerEngineRow(t *testing.T) {
	for _, r := range Rows() {
		if strings.HasPrefix(r.Key, "layer.defaults.engine") || r.Key == "engines" || r.Key == "engine" {
			t.Errorf("%s is a registry row", r.Key)
		}
	}
}
