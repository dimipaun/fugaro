package credsvc

import (
	"context"
	"errors"
	"regexp"
	"sync"
	"time"

	"github.com/dimipaun/fugaro/internal/creds"
)

// leaseReleaser is the installation scope's optional capability to drop a
// run's lease. A workspace scope does not implement it: its state is the
// workspace's own and a lease there is never freed from a member's outcome.
type leaseReleaser interface {
	releaseLease(ctx context.Context, run creds.Run) error
}

// stateLeaseReleaser is what an installation's state store may offer.
type stateLeaseReleaser interface {
	ReleaseLease(ctx context.Context, run creds.Run) error
}

func (sc installationScope) releaseLease(ctx context.Context, run creds.Run) error {
	r, ok := sc.s.cfg.State.(stateLeaseReleaser)
	if !ok {
		return errors.New("this installation's state cannot release a lease")
	}
	return r.ReleaseLease(ctx, run)
}

// freeEndedLeases drops the lease of every holder whose outcome is written,
// when the refusal is only about leases, and reports whether it dropped any.
// Only an "ended" answer drops one: a read error or a bad run id keeps it, and
// a live run's lease is never touched.
func (s *Server) freeEndedLeases(ctx context.Context, err error) bool {
	var until *creds.ExhaustedUntil
	if !errors.As(err, &until) || !until.LeaseOnly {
		return false
	}
	sc := scopeOfCall(ctx, s)
	rel, ok := sc.(leaseReleaser)
	if !ok {
		return false
	}
	dropped := false
	for _, h := range until.Holders {
		ended, rerr := s.ticketRunEnded(ctx, sc, h.Slug, h.Run)
		if rerr != nil {
			s.log.Warn("credsvc: a lease holder's outcome could not be read, so its lease is kept", "run", h.Run, "error", rerr)
			continue
		}
		if !ended {
			continue
		}
		if derr := rel.releaseLease(ctx, creds.Run{Slug: h.Slug, ID: h.Run}); derr != nil {
			s.log.Warn("credsvc: an ended run's lease could not be dropped", "run", h.Run, "error", derr)
			continue
		}
		s.leaseWaits.forget(h.Slug, h.Run)
		s.log.Info("credsvc: dropped the lease of a finished run", "held_by", shortRun(h.Run))
		dropped = true
	}
	return dropped
}

// releaseOwnLease drops the pausing run's own lease, best effort.
func (s *Server) releaseOwnLease(ctx context.Context, run creds.Run) {
	if rel, ok := scopeOfCall(ctx, s).(leaseReleaser); ok {
		if err := rel.releaseLease(ctx, run); err != nil {
			s.log.Warn("credsvc: a pausing run's lease could not be dropped", "run", run.ID, "error", err)
		}
	}
}

// leaseHeldCause is the cause of a wait only leases hold: the credential, the
// holder's short run id and when its lease lapses. Never a value.
func leaseHeldCause(until *creds.ExhaustedUntil, reset time.Time) string {
	holder := until.Holders[0]
	for _, h := range until.Holders {
		if h.Until.Equal(until.At) {
			holder = h
			break
		}
		if h.Until.Before(holder.Until) {
			holder = h
		}
	}
	return until.Earliest + ": held by run " + shortRun(holder.Run) + " until " + reset.UTC().Format(time.RFC3339)
}

var leaseHeldRE = regexp.MustCompile(`^\S+: held by run (\w+) until `)

// LeaseHolder is the short id of the run an answer's cause says holds the
// credential (leaseHeldCause), "" for every other cause.
func LeaseHolder(why string) string {
	if m := leaseHeldRE.FindStringSubmatch(why); m != nil {
		return m[1]
	}
	return ""
}

// leaseWaitBook records the stages that already took their one lease-only wait
// in the job, so a renewing holder cannot keep a run waiting for ever.
type leaseWaitBook struct {
	mu   sync.Mutex
	seen map[string]bool
}

func (b *leaseWaitBook) first(slug, run, stage string) bool {
	b.mu.Lock()
	defer b.mu.Unlock()
	k := pauseKey(slug, run) + "\x00" + stage
	if b.seen[k] {
		return false
	}
	if b.seen == nil {
		b.seen = map[string]bool{}
	}
	b.seen[k] = true
	return true
}

func (b *leaseWaitBook) forget(slug, run string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	p := pauseKey(slug, run) + "\x00"
	for k := range b.seen {
		if len(k) >= len(p) && k[:len(p)] == p {
			delete(b.seen, k)
		}
	}
}

// shortRun is the last four characters of a run id, how a run is named in a line.
func shortRun(run string) string {
	if len(run) > 4 {
		return run[len(run)-4:]
	}
	return run
}
