package credsvc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/dimipaun/fugaro/internal/budget"
	"github.com/dimipaun/fugaro/internal/identitywire"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

// launchMarkLease is how long a `starting` mark belongs to its POST. It is
// strictly longer than the POST's own deadline, so a mark past it belongs to a
// POST that has returned or died.
const launchMarkLease = 5 * time.Minute

// ErrLaunched is the store's answer to a ticket write on a run the credentials
// service launched, or whose launch mark this write no longer owns.
var ErrLaunched = errors.New("credsvc: this run was launched through the credentials service")

// ErrLaunchMarkMoved is a mark write that lost its create or its ETag: another
// POST wrote first, and the caller re-reads.
var ErrLaunchMarkMoved = errors.New("credsvc: the launch mark moved")

const (
	launchStarting  = "starting"
	launchStarted   = "started"
	launchAmbiguous = "ambiguous"
)

// launchMarkPath is outside the issuance record's node: a child there would be
// read by decodeRecord's strict decode and break every release's reader.
func launchMarkPath(slug, run string) (string, error) {
	if slug == "" || run == "" {
		return "", errors.New("credsvc: the launch mark's path names no repository slug or no run")
	}
	return "creds/launch/" + budget.Key(slug) + "/" + budget.Key(run), nil
}

// launchMark is the node. Its writer is this service only, but a newer revision
// may add a member or a state, so the read is lenient and an unknown state is
// a launched run, never a relaunchable one.
type launchMark struct {
	Caller string    `json:"caller"`
	State  string    `json:"state"`
	At     time.Time `json:"at"`
	Nonce  string    `json:"nonce"`
	// TaskDigest is the task.json this launch was checked against. It waits here
	// for the claim because every release reads this node leniently.
	TaskDigest string `json:"task_digest,omitempty"`
}

type launchExit int

const (
	exitCreate launchExit = iota
	exitLaunched
	exitTakeover
)

// launchMarkExit is the one place that says what a POST by caller does with the
// mark it read (nil: none). A mark with no record is a `starting` mark whose
// POST died before its record write, so it takes the lease row; a claimed
// record is PutLaunch's ErrClaimed, which ends in `started`.
func launchMarkExit(m *launchMark, caller string, now time.Time) launchExit {
	switch {
	case m == nil:
		return exitCreate
	case m.State == launchStarting && now.Sub(m.At) <= launchMarkLease:
		return exitLaunched
	case m.State == launchStarting || m.State == launchAmbiguous:
		if sameAccount(m.Caller, caller) {
			return exitTakeover
		}
		return exitLaunched
	}
	return exitLaunched
}

// LaunchMarks is the launch's side of the store: a store without it is one that
// serves no launch.
type LaunchMarks interface {
	GetLaunchMark(ctx context.Context, slug, run string) (m launchMark, etag string, found bool, err error)
	CreateLaunchMark(ctx context.Context, slug, run string, m launchMark) error
	UpdateLaunchMark(ctx context.Context, slug, run, etag string, m launchMark) error
	DeleteLaunchMark(ctx context.Context, slug, run, etag string) error
	PutLaunch(ctx context.Context, slug, run string, rec identitywire.Record, mark launchMark) error
	Withdraw(ctx context.Context, slug, run, ticketHash string) error
	RegisterJob(ctx context.Context, slug, run string, job identitywire.JobName, jobID, ticketHash string) error
}

var _ LaunchMarks = rtdbIssuanceStore{}

func (s rtdbIssuanceStore) GetLaunchMark(ctx context.Context, slug, run string) (launchMark, string, bool, error) {
	path, err := launchMarkPath(slug, run)
	if err != nil {
		return launchMark{}, "", false, err
	}
	var raw json.RawMessage
	etag, found, err := s.db.GetETag(ctx, path, &raw)
	if err != nil {
		return launchMark{}, "", false, &identitywire.StoreError{Path: path, Err: err}
	}
	if !found {
		return launchMark{}, etag, false, nil
	}
	var m launchMark
	if err := json.Unmarshal(raw, &m); err != nil {
		return launchMark{}, "", false, &identitywire.StoreError{Path: path, Err: fmt.Errorf("the launch mark is not one this release can read: %w", err)}
	}
	m.State = markState(m.State)
	return m, etag, true, nil
}

// markState reads a state a newer release wrote as a started launch.
func markState(s string) string {
	if s == launchStarting || s == launchAmbiguous {
		return s
	}
	return launchStarted
}

// ResumerRecords is what this service holds of the run that resumes a pause, for
// a reader with its own access to the database (doctor, update): started is a
// claimed identity or a started launch, which `fugaro cancel` of the pause is
// refused for, and orchestrators is an attempt the orchestrator began, which no
// person's resume can take over. It decodes only what it asks, so a record of any
// release answers.
func ResumerRecords(ctx context.Context, db Getter, slug, run string) (started, orchestrators bool, err error) {
	var rec struct {
		Class   identitywire.CallerClass `json:"class"`
		Claimed struct {
			Account string `json:"account"`
		} `json:"claimed"`
	}
	path, err := issuancePath(slug, run)
	if err != nil {
		return false, false, err
	}
	if _, err := db.Get(ctx, path, &rec); err != nil {
		return false, false, err
	}
	if path, err = launchMarkPath(slug, run); err != nil {
		return false, false, err
	}
	var m launchMark
	marked, err := db.Get(ctx, path, &m)
	if err != nil {
		return false, false, err
	}
	started = rec.Claimed.Account != "" || marked && markState(m.State) == launchStarted
	return started, rec.Class == identitywire.ClassOrchestrator, nil
}

func (s rtdbIssuanceStore) CreateLaunchMark(ctx context.Context, slug, run string, m launchMark) error {
	return s.writeLaunchMark(ctx, slug, run, "null_etag", m)
}

func (s rtdbIssuanceStore) UpdateLaunchMark(ctx context.Context, slug, run, etag string, m launchMark) error {
	return s.writeLaunchMark(ctx, slug, run, etag, m)
}

func (s rtdbIssuanceStore) DeleteLaunchMark(ctx context.Context, slug, run, etag string) error {
	return s.writeLaunchMark(ctx, slug, run, etag, nil)
}

func (s rtdbIssuanceStore) writeLaunchMark(ctx context.Context, slug, run, etag string, v any) error {
	path, err := launchMarkPath(slug, run)
	if err != nil {
		return err
	}
	switch err := s.db.PutIfMatch(ctx, path, etag, v); {
	case err == nil:
		return nil
	case errors.Is(err, rtdb.ErrPrecondition):
		return ErrLaunchMarkMoved
	default:
		return &identitywire.StoreError{Path: path, Err: err}
	}
}

// PutLaunch is the launch's own replace of the record. It reads the stored mark
// inside the compare-and-set and never trusts the argument beyond its nonce.
func (s rtdbIssuanceStore) PutLaunch(ctx context.Context, slug, run string, rec identitywire.Record, mark launchMark) error {
	path, err := issuancePath(slug, run)
	if err != nil {
		return err
	}
	var stored launchMark
	var have bool
	gate := func() (err error) {
		stored, _, have, err = s.GetLaunchMark(ctx, slug, run)
		return err
	}
	_, err = s.update(ctx, path, gate, func(cur identitywire.Record, found bool) (identitywire.Record, bool, error) {
		if !have || stored.Nonce != mark.Nonce || stored.State == launchStarted || !sameAccount(stored.Caller, rec.Caller) {
			return cur, false, ErrLaunched
		}
		return replaceRecord(cur, found, rec)
	})
	return err
}
