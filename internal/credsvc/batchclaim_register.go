package credsvc

import (
	"context"
	"errors"

	"github.com/dimipaun/fugaro/internal/identitywire"
)

// BatchEnabledEnv is the deploy input that turns Batch on in this service:
// whether this installation has opted in, taken from the published fact by the
// update that deploys it. Anything but BatchOnValue, or nothing, is off: a
// deploy that forgot the input serves no Batch run rather than every one.
const BatchEnabledEnv = "FUGARO_BATCH_ON"

// BatchOnValue is the one value BatchEnabledEnv is on for. The module renders it
// (credentials.tf) and internal/cli's credentials_serve.go reads it.
const BatchOnValue = "1"

// ErrJobNotThisRuns is a registration on a record that is not the one this
// launch wrote: another job's, or another ticket's.
var ErrJobNotThisRuns = errors.New("credsvc: the record is not the one this job was created for")

// ErrJobAlreadyRegistered is a write on a record that already carries a job's
// id. The id is written once: a job deleted and created again under the same
// name is another job, and a record that took its id could be claimed by it.
var ErrJobAlreadyRegistered = errors.New("credsvc: this run's job id is already registered")

// RegisterJob writes the id of the job a launch created on the record that
// launch wrote, which its ticket's hash names. Until then the record's job has
// no id and no VM can claim it (checkClaimVM).
func (s rtdbIssuanceStore) RegisterJob(ctx context.Context, slug, run string, job identitywire.JobName, jobID, ticketHash string) error {
	path, err := issuancePath(slug, run)
	if err != nil {
		return err
	}
	_, err = s.update(ctx, path, nil, func(cur identitywire.Record, found bool) (identitywire.Record, bool, error) {
		switch {
		case !found:
			return cur, false, identitywire.ErrNoRecord
		case cur.Job != job || cur.TicketHash != ticketHash:
			return cur, false, ErrJobNotThisRuns
		case cur.JobID != "":
			return cur, false, ErrJobAlreadyRegistered
		case cur.Claimed.Account != "":
			return cur, false, identitywire.ErrClaimed
		}
		cur.JobID = jobID
		return cur, true, nil
	})
	return err
}
