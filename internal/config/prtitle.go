package config

import (
	"fmt"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/dimipaun/fugaro/internal/gitprov"
)

const (
	maxTitlePattern = 200
	maxTitlePrefix  = 64
	// titleSample follows the prefix when the pattern is tried on it: a
	// pattern may require text after the prefix.
	titleSample = "Example title"
)

// titleRuleProblems judges the two git.pr title keys, at at+".title_pattern"
// and at+".title_fallback_prefix". No message quotes either value: a layer's
// text must not be echoed.
func titleRuleProblems(at, pattern, prefix string) []Problem {
	var ps []Problem
	add := func(key, msg string) { ps = append(ps, Problem{Path: at + "." + key, Message: msg}) }
	var re *regexp.Regexp
	if msg := titleTextProblem(pattern, maxTitlePattern); msg != "" {
		add("title_pattern", msg)
	} else if pattern != "" {
		var err error
		if re, err = regexp.Compile(pattern); err != nil {
			add("title_pattern", "is not a valid RE2 pattern")
		}
	}
	switch msg := titleTextProblem(prefix, maxTitlePrefix); {
	case prefix == "":
	case msg != "":
		add("title_fallback_prefix", msg)
	case strings.HasPrefix(prefix, strings.TrimSpace(gitprov.DraftPrefix)):
		add("title_fallback_prefix", "must not start with [DRAFT]")
	case scrubbedPrefix(prefix):
		add("title_fallback_prefix", "must not contain a Fugaro status or report marker")
	case re != nil && !re.MatchString(prefix+titleSample):
		add("title_fallback_prefix", "is rejected by title_pattern when followed by \""+titleSample+"\"")
	}
	return ps
}

func titleTextProblem(s string, limit int) string {
	switch {
	case utf8.RuneCountInString(s) > limit:
		return fmt.Sprintf("must be at most %d characters", limit)
	case strings.ContainsFunc(s, func(r rune) bool { return unicode.IsControl(r) || r == '\u2028' || r == '\u2029' }):
		return "must not contain a control character or line break"
	}
	return ""
}

// scrubbedPrefix reports whether the runner's title scrub (internal/runner's
// scrubDescription) would change prefix apart from trimming it: the prefix is
// added after the scrub.
func scrubbedPrefix(prefix string) bool {
	s := strings.TrimSpace(prefix)
	return strings.TrimSpace(gitprov.StripMarkers(gitprov.StripStatus(s))) != s ||
		strings.Contains(strings.ToLower(s), "fugaro:status")
}

// titleRuleWarnings is for the repository's own prefix only: a layer's prefix
// over repositories with no pattern is deliberate.
func titleRuleWarnings(c *Config) []Problem {
	if !c.RepoTitlePrefixSet || c.Git.PR.TitleFallbackPrefix == "" || c.Git.PR.TitlePattern != "" {
		return nil
	}
	return []Problem{{Path: "git.pr.title_fallback_prefix", Message: "does nothing without git.pr.title_pattern"}}
}
