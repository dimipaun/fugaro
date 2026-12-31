package credsvc

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/identitywire"
)

// HoldReader answers whether new runs of slug are on hold at now; "" asks for
// the project's hold alone. Only the routes that start a run ask it, so a run in
// progress never meets a hold.
type HoldReader interface {
	Held(ctx context.Context, slug string, now time.Time) (bool, error)
}

// RTDBHolds reads the holds `fugaro project hold` writes.
type RTDBHolds struct {
	// DB is the database; *rtdb.Client is one.
	DB budget.KillGetter
}

func (h RTDBHolds) Held(ctx context.Context, slug string, now time.Time) (bool, error) {
	var (
		holds budget.Holds
		err   error
	)
	if slug == "" {
		holds, err = budget.ReadGlobalHold(ctx, h.DB)
	} else {
		holds, err = budget.ReadHolds(ctx, h.DB, slug)
	}
	if err != nil {
		return false, err
	}
	in, _ := holds.InForce(now)
	return in != nil, nil
}

// launchHeld reports whether a hold stops a launch of slug. run and resumes name
// a resume, and one whose pause this service already marked for run was accepted
// before the hold: it is not held. Only the service's own record says so,
// because a job can write the task and the ask.
func (s *Server) launchHeld(ctx context.Context, slug, run, resumes string) (bool, error) {
	if s.cfg.Holds == nil {
		return false, errors.New("this service has no reader of the holds on new runs")
	}
	held, err := s.cfg.Holds.Held(ctx, slug, s.now())
	if err != nil {
		return false, fmt.Errorf("the holds on new runs could not be read: %w", err)
	}
	if !held || !resumeValid(resumes) {
		return held, nil
	}
	store := s.pauseStore()
	if store == nil {
		return false, errors.New("this service holds no pause records")
	}
	p, found, err := store.Pause(ctx, slug, resumes)
	if err != nil {
		return false, fmt.Errorf("the pause of a held resume could not be read: %w", err)
	}
	return !found || p.ResumedBy != run, nil
}

// holdUnread is the answer when launchHeld fails: an outage, never a pass.
const holdUnread = "whether new runs are on hold could not be read"

// holdAudit is the audit status and reason of a refusal type. A hold's type is
// not a status an audit line may carry, so it goes in the reason.
func holdAudit(typ string) (status, reason string) {
	if typ == identitywire.LaunchHeld {
		return ErrorStateUnavailable, typ
	}
	return typ, ""
}
