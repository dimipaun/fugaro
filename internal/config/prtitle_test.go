package config

import (
	"strconv"
	"strings"
	"testing"
)

// titleRepo resolves a fugaro.yaml whose git.pr holds the given keys.
func titleRepo(pattern, prefix string) (*Config, []Problem) {
	y := minimalRepo + "git:\n  pr:\n"
	if pattern != "" {
		y += "    title_pattern: " + strconv.Quote(pattern) + "\n"
	}
	if prefix != "" {
		y += "    title_fallback_prefix: " + strconv.Quote(prefix) + "\n"
	}
	l, ps := ParseProjectRepos([]byte(testLayer), testAnchor)
	if len(ps) > 0 {
		return nil, ps
	}
	c, _, ps := Resolve([]byte(y), l)
	return c, ps
}

func wantTitleProblem(t *testing.T, ps []Problem, path, part string) {
	t.Helper()
	for _, p := range ps {
		if p.Path == path && strings.Contains(p.Message, part) {
			if n := len(p.Path + ": " + p.Message); n > 140 {
				t.Errorf("message is %d characters: %s", n, p.Message)
			}
			return
		}
	}
	t.Errorf("no %q problem at %s: %v", part, path, ps)
}

func TestTitleRuleBadPatternRefused(t *testing.T) {
	_, ps := titleRepo("(?=secretish)", "")
	wantTitleProblem(t, ps, "git.pr.title_pattern", "not a valid RE2 pattern")
	if strings.Contains(ps[0].Message, "secretish") {
		t.Errorf("message echoes the pattern: %s", ps[0].Message)
	}
}

func TestTitleRulePrefixMustMatch(t *testing.T) {
	_, ps := titleRepo(`^\[ACME-\d+\] `, "[NO TICKET] ")
	wantTitleProblem(t, ps, "git.pr.title_fallback_prefix", "rejected by title_pattern")
}

func TestTitleRulePrefixNeedsSampleText(t *testing.T) {
	if _, ps := titleRepo(`^\[NO TICKET\] \S`, "[NO TICKET] "); len(ps) > 0 {
		t.Fatal(ps)
	}
}

func TestTitleRuleLimits(t *testing.T) {
	for _, tc := range []struct{ name, pattern, prefix, key, part string }{
		{"long pattern", strings.Repeat("a", 201), "", "title_pattern", "at most 200"},
		{"long prefix", "", strings.Repeat("a", 65), "title_fallback_prefix", "at most 64"},
		{"pattern break", "a\nb", "", "title_pattern", "line break"},
		{"prefix control", "", "a\tb", "title_fallback_prefix", "control character"},
		{"draft", "", "[DRAFT] ", "title_fallback_prefix", "[DRAFT]"},
		{"marker", "", "fugaro:" + "status ", "title_fallback_prefix", "marker"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wantTitleProblem(t, titleRuleProblems("git.pr", tc.pattern, tc.prefix), "git.pr."+tc.key, tc.part)
		})
	}
	if ps := titleRuleProblems("git.pr", strings.Repeat("a", 200), ""); len(ps) > 0 {
		t.Error(ps)
	}
}

func TestTitleRuleSpecExamplePasses(t *testing.T) {
	c, ps := titleRepo(`^\[(ACME-\d+|NO TICKET)\] `, "[NO TICKET] ")
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	if w := titleRuleWarnings(c); len(w) > 0 {
		t.Error(w)
	}
}

func TestTitleRulePrefixAloneWarns(t *testing.T) {
	c, ps := titleRepo("", "[NO TICKET] ")
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	wantTitleProblem(t, CheckWarnings(c, t.TempDir(), nil), "git.pr.title_fallback_prefix", "does nothing without git.pr.title_pattern")
}

func TestTitleRuleLayerPrefixAloneIsSilent(t *testing.T) {
	l := mustLayer(t, strings.Replace(testLayer, "    pr:\n", "    pr:\n      title_fallback_prefix: 'A '\n", 1))
	c, _, ps := Resolve([]byte(minimalRepo), l)
	if len(ps) > 0 {
		t.Fatal(ps)
	}
	if w := titleRuleWarnings(c); len(w) > 0 {
		t.Error(w)
	}
}

func TestLayerTitleRuleRefused(t *testing.T) {
	layer := strings.Replace(testLayer, "    pr:\n", "    pr:\n      title_pattern: '('\n", 1)
	_, ps := ParseProjectRepos([]byte(layer), testAnchor)
	wantTitleProblem(t, ps, "defaults.git.pr.title_pattern", "not a valid RE2 pattern")
}
