package runner

// titleMissNote names the key and never quotes the pattern: it is published.
const titleMissNote = "the pull request title does not match git.pr.title_pattern; it was opened as written"

// applyTitleRule is title, with the fallback prefix when only that makes it
// match git.pr.title_pattern. A pattern that does not compile is no rule:
// bootstrap refuses one, and a title must never stop a run.
func (r *run) applyTitleRule(title string) string {
	re, err := r.cfg.Git.PR.TitleRule()
	if err != nil || re == nil || re.MatchString(title) {
		return title
	}
	if prefixed := r.cfg.Git.PR.TitleFallbackPrefix + title; re.MatchString(prefixed) {
		return prefixed
	}
	return title
}

// noteTitle records whether the title just sent matches, for the report and
// the status section. Called where a title is sent, not where one is computed.
func (r *run) noteTitle(title string) {
	re, err := r.cfg.Git.PR.TitleRule()
	r.pr.titleMissed = err == nil && re != nil && !re.MatchString(title)
}

func (r *run) titlePart() string {
	if !r.pr.titleMissed {
		return ""
	}
	return titleMissNote
}
