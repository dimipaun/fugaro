package redact

import (
	"regexp"
	"slices"
	"strings"
)

// Match is one secret-shaped span Detect found: the pattern's name and the
// line it starts on. It never carries the matched text.
type Match struct {
	Pattern string
	Line    int
}

// tokenShapeNames names tokenShapes by index; TestDetectNamesEveryShape holds
// the two lists to one length.
var tokenShapeNames = []string{
	"Anthropic or OpenAI key", "Stripe key", "GitHub token", "GitHub fine-grained token",
	"GitLab token", "Slack token", "AWS access key id", "Google API key",
	"Google OAuth access token", "Bitbucket token", "Bitbucket access token", "Atlassian token",
	"npm token", "Hugging Face token", "Google OAuth client secret", "JWT",
}

// Detect reports each credential shape in text whose own spelling names it: a
// private-key block, the token shapes the pattern pass knows and a Google
// refresh token. The context rules (a header, a password=, a bare base64 line)
// are left out: documentation spells their shapes with placeholders.
func Detect(text string) []Match {
	rules := []struct {
		name string
		re   *regexp.Regexp
	}{{"private key", keyBlock}, {"Google refresh token", googleRefresh}}
	for i, re := range tokenShapes {
		rules = append(rules, struct {
			name string
			re   *regexp.Regexp
		}{tokenShapeNames[i], re})
	}
	var out []Match
	for _, r := range rules {
		for _, loc := range r.re.FindAllStringIndex(text, -1) {
			m := Match{Pattern: r.name, Line: strings.Count(text[:loc[0]], "\n") + 1}
			if !slices.Contains(out, m) {
				out = append(out, m)
			}
		}
	}
	slices.SortFunc(out, func(a, b Match) int {
		if a.Line != b.Line {
			return a.Line - b.Line
		}
		return strings.Compare(a.Pattern, b.Pattern)
	})
	return out
}
