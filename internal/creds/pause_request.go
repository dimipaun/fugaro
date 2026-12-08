package creds

import (
	"context"
	"encoding/json"
	"fmt"

	"github.com/dimipaun/fugaro/internal/routing"
)

// The pause request (docs/model-credentials-routing/contract-pause.md, the
// launcher's own pause): the record a run's LAUNCHER leaves when it asks the
// run to suspend itself at its next quiet point, and the whole of what the
// run's own /pause is honoured from when no credential decision said pause.
//
// IT IS THE SERVICE'S OWN RECORD AND IT IS DURABLE. The request is made from
// the launcher's terminal and the run meets it minutes later, at its next quiet
// point, so the two calls are apart and Cloud Run may scale to zero between
// them: a request held in the service's memory would leave a run suspending
// itself against a service that had forgotten, which is a run ended as a
// credential-starved one over an act the launcher really asked for. It lives
// where the service's other records live — under the paths the database rules
// deny every run token — and it is deleted once the pause it asked for is
// recorded.
//
// It carries the launcher the service itself verified (never the job's word)
// and the instant the launcher asked to be resumed at, in the same epoch
// milliseconds the pause record and the node keep instants in. What it does NOT
// carry is any credential: the request names no secret, reads no bundle entry
// and issues nothing.
const pathPauseRequests = "creds/pause-requests"

// PathPauseRequest is the service's record of one launcher's pause request: its
// repository and the run id, both escaped for the database exactly as every
// other path in this package is.
func PathPauseRequest(slug, run string) string {
	return pathPauseRequests + "/" + seg("slug", slug) + "/" + seg("run id", run)
}

// PauseRequest is one launcher's request that a run of theirs suspend itself.
//
// Both members are facts the service read: the launcher out of the caller's own
// verified identity, and the instant out of the request the launcher made. The
// run's own job contributes nothing to either — the job does not even name
// which pause it is reporting (runstore.PausePath carries no member at all) —
// and the job cannot write this record, which is what keeps a run's agent from
// suspending itself on a request nobody made.
type PauseRequest struct {
	// Launcher is the verified principal of the caller that asked (R7): a
	// person's Google subject, or a verified service account's address. The
	// run's own slip must name the same principal before the pause is recorded,
	// so a run draws on the pool of the launcher whose request it answers.
	Launcher routing.Principal `json:"launcher"`
	// ResumeAt is the instant the launcher asked the run back at, in epoch
	// milliseconds UTC — the unit the pause record and the node keep instants
	// in. It is the launcher's figure and not the job's, and the node is
	// written with it: the service's own record of the request is what makes it
	// the service's figure at the pause (R8, D3189).
	ResumeAt int64 `json:"resume_at"`
}

// checkWritable holds a pause request to the members nothing can be recorded
// without: fail closed at the writer, where the mistake is, rather than at the
// /pause that would be refused minutes later over a record the service itself
// wrote.
func (r PauseRequest) checkWritable() error {
	switch {
	case !r.Launcher.Valid():
		return fmt.Errorf("%w: it names no launcher", ErrPauseMalformed)
	case r.ResumeAt <= 0:
		return fmt.Errorf("%w: it names no resume instant", ErrPauseMalformed)
	}
	return nil
}

// WritePauseRequest records a launcher's request. A second request for the same
// run replaces the first: a launcher that asks again is a launcher who changed
// their mind about when the run should come back, and one run answers one
// request however many times it was asked. Nothing here compares the instant
// with the clock — the route that reads the call refuses one already past,
// where a person can still read the refusal.
func (s *RTDBStore) WritePauseRequest(ctx context.Context, slug, run string, r PauseRequest) error {
	if slug == "" || run == "" {
		return ErrPauseMalformed
	}
	if err := r.checkWritable(); err != nil {
		return err
	}
	_, err := cas(ctx, s.db(), PathPauseRequest(slug, run), s.attempts(), func(PauseRequest, bool) (PauseRequest, error) {
		return r, nil
	})
	if err != nil {
		return fmt.Errorf("creds: writing the pause request of run %q: %w", run, err)
	}
	return nil
}

// PauseRequest reads one run's pause request: found is false for a run no
// launcher asked to pause, which is every run that pauses because a credential
// ran out. The record is decoded with the strict decoder, as every record in
// this package is: a member this release does not model would otherwise be
// dropped silently, and a dropped member here is a resume instant nobody reads.
func (s *RTDBStore) PauseRequest(ctx context.Context, slug, run string) (PauseRequest, bool, error) {
	if slug == "" || run == "" {
		return PauseRequest{}, false, ErrPauseMalformed
	}
	raw := json.RawMessage{}
	_, found, err := s.db().GetETag(ctx, PathPauseRequest(slug, run), &raw)
	if err != nil {
		return PauseRequest{}, false, fmt.Errorf("creds: reading the pause request of run %q: %w", run, err)
	}
	if !found {
		return PauseRequest{}, false, nil
	}
	r, err := decodeStrict[PauseRequest](raw)
	if err != nil {
		return PauseRequest{}, false, fmt.Errorf("creds: reading the pause request of run %q: %w", run, err)
	}
	if err := r.checkWritable(); err != nil {
		return PauseRequest{}, false, fmt.Errorf("creds: reading the pause request of run %q: %w", run, err)
	}
	return r, true, nil
}

// EndPauseRequest drops a run's request, which is what recording the pause it
// asked for does: the run answered the request, and the record of the pause —
// and the node the orchestrator resumes from — carries everything a resume
// needs from then on. A run no launcher asked to pause has nothing to drop and
// is not an error: the caller may be a service that answered the same call
// twice.
func (s *RTDBStore) EndPauseRequest(ctx context.Context, slug, run string) error {
	if slug == "" || run == "" {
		return ErrPauseMalformed
	}
	path := PathPauseRequest(slug, run)
	var raw json.RawMessage
	etag, found, err := s.db().GetETag(ctx, path, &raw)
	if err != nil {
		return fmt.Errorf("creds: ending the pause request of run %q: %w", run, err)
	}
	if !found {
		return nil
	}
	if err := s.db().PutIfMatch(ctx, path, etag, nil); err != nil {
		return fmt.Errorf("creds: ending the pause request of run %q: %w", run, err)
	}
	return nil
}
