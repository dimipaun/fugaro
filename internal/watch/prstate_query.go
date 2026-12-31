package watch

import (
	"context"
	"errors"
)

// MergeNow asks gh, now, whether one pull request URL is merged.
//
// `fugaro plan status` finishes its document before it prints it, and a task
// whose pull request is merged is done (GV1.6). The lookup lives here rather
// than in the CLI on purpose: the URL is matched against this package's own
// anchored ghPRURL before anything is spawned, the argv is built from the
// parsed owner, repository and number with the host pinned, and the process
// group, the capped pipe and the fixed environment are ask's.
//
// It answers (false, false) for everything it cannot tell: no gh, a URL that is
// not a GitHub pull request URL, a lookup that failed or timed out, and a
// nil PRState. The caller reads it as "merge unknown", never as "not merged".
//
// The one thing remembered is noGH, which says gh will not appear while this
// process lives: a caller asking about several URLs spawns LookPath once rather
// than once per URL.
func (p *PRState) MergeNow(ctx context.Context, url string) (merged, known bool) {
	if p == nil {
		return false, false
	}
	ref, ok := parsePRURL(url)
	if !ok || (ref.bb && p.bitbucket == nil) {
		return false, false
	}

	p.mu.Lock()
	noGH := p.noGH && !ref.bb
	p.mu.Unlock()
	if noGH {
		return false, false
	}

	// The caller's context is bounded here too: a plan status read that is
	// cancelled (a Ctrl-C, a console that has gone away) must not wait out one
	// lookup per pull request.
	cctx, cancel := context.WithTimeout(ctx, p.timeout)
	defer cancel()
	state, err := p.ask(cctx, ref)
	if err != nil {
		if errors.Is(err, errGHNotFound) {
			p.mu.Lock()
			p.noGH = true
			p.mu.Unlock()
		}
		return false, false
	}
	return state == prMerged, state != prUnknown
}

// PRRepo is the owner/name a GitHub pull request URL names, read with the same
// anchored pattern MergeNow matches before it spawns anything; ok is false for
// every URL MergeNow would not ask about (a Bitbucket one included: its lookup
// is the caller's option). A caller that must not let a job point
// at somebody else's pull request compares this with its own repository before
// it asks.
func PRRepo(url string) (repo string, ok bool) {
	ref, ok := parseGHPRURL(url)
	if !ok {
		return "", false
	}
	return ref.owner + "/" + ref.repo, true
}
