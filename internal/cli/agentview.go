package cli

import (
	"context"

	"github.com/dimipaun/fugaro/internal/localcfg"
)

// loadView is the one reader of <project>.yaml for a stage that applies it. In a
// coding agent's session with a published document it returns the file with the
// project keys the owner published, the overlay setProject makes, so no
// unpublished key reaches a converge (D4105, R28); anywhere else it is the file.
// A failed read of the document is the refusal the door holds, before any write.
func (r *initRun) loadView(ctx context.Context, path string) (*localcfg.Config, error) {
	lc, err := localcfg.Load(path)
	if err != nil {
		return nil, userErr("%s: %v", path, err)
	}
	return r.viewOf(lc)
}

// viewOf is loadView for a config the caller already parsed (bytes it holds).
// It uses the view the run pulled, never a second read: an update pinned one.
func (r *initRun) viewOf(lc *localcfg.Config) (*localcfg.Config, error) {
	if r.lc == nil {
		// No door has pulled yet.
		r.pullAgentView(lc)
	}
	if r.agentViewErr != nil {
		return nil, r.agentViewErr
	}
	if r.agentPub == nil {
		return lc, nil
	}
	return r.agentViewOf(lc), nil
}

// agentViewOf is lc with the published document's project keys and lc's own
// local ones (R9, R14, R17).
func (r *initRun) agentViewOf(lc *localcfg.Config) *localcfg.Config {
	return lc.WithPublished(r.agentPub, keepMovedKeys(lc, r.agentGen))
}

// reloadWritten is loadView for bytes a stage just wrote itself: the view of
// them, or keep when they do not parse or the view cannot be had (the stage's
// own write reports that).
func (r *initRun) reloadWritten(b []byte, keep *localcfg.Config) *localcfg.Config {
	// ParseJoined, loadView's own read: a top-level key this release does not
	// know is set aside, never a reason to keep the stale config (#6968).
	cur, err := localcfg.ParseJoined(b)
	if err != nil {
		return keep
	}
	fillFromLayer(cur)
	if v, err := r.viewOf(cur); err == nil {
		return v
	}
	return keep
}

// adoptView makes a refresh run inside another run take that run's view, so a
// refresh stage of `update` applies the update's pinned generation and not a
// newer one.
func (r *initRun) adoptView(from *initRun, lc *localcfg.Config) {
	r.agentPub, r.agentFile, r.agentData, r.agentGen = from.agentPub, from.agentFile, from.agentData, from.agentGen
	r.lc = lc
	if r.agentPub != nil {
		*lc = *r.agentViewOf(lc) // idempotent: lc may be a fresh read of the file
	}
}
