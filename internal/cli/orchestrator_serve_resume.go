package cli

import (
	"context"
	"io"
	"time"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/rtdb"
)

// residentResumeOpen opens one tick's pause seams and the func that releases
// them. It is per tick because the environment is: a launch opens its own.
type residentResumeOpen func(ctx context.Context) (orchestrator.PauseReader, orchestrator.ResumeLauncher, func(), error)

// residentResumeSeams reads the pauses over the service's database (the concrete
// client, which the store interface hides) and the runs bucket of one opened
// environment. The pull-request reader is nil: a pause is then resumed, never
// closed on a merge nobody read.
func residentResumeSeams(db *rtdb.Client, open func(context.Context) (*cloudEnv, error), errw io.Writer) residentResumeOpen {
	tries := &resumeTries{}
	return func(ctx context.Context) (orchestrator.PauseReader, orchestrator.ResumeLauncher, func(), error) {
		env, err := open(ctx)
		if err != nil {
			return nil, nil, nil, err
		}
		env.launchService = residentService(ctx, env)
		env.ciIdentity = residentIdentity // the gate reads env, not the resume's copy
		return &orchestratorPauseReader{db: db, b: &orchestratorRunBucket{env: env}, warn: pauseWarn(errw)},
			&orchestratorPauseLauncher{env: env, identity: residentIdentity, warn: errw, now: time.Now, tries: tries},
			env.Close, nil
	}
}

// resumeDue runs after carry, which has already read the clock and the switch,
// so a tick that read neither never gets here.
func (s *residentOrchestrator) resumeDue(ctx context.Context, caps orchestrator.Caps, now time.Time, pass *orchestratorPass) {
	if s.resume == nil {
		return
	}
	pauses, launcher, done, err := s.resume(ctx)
	if err != nil {
		s.log.Warn("the tick could not open the pauses",
			"process", orchestratorProcessName, "orchestrator", s.id, "error", oneLine(err.Error()))
		return
	}
	if done != nil {
		defer done()
	}
	out, err := orchestrator.ResidentResumes(ctx, pauses, launcher, caps, now)
	pass.Resumed = out.Resumed + out.Closed
	if err != nil {
		s.log.Warn("the tick could not read the pauses",
			"process", orchestratorProcessName, "orchestrator", s.id, "error", oneLine(err.Error()))
	}
	for _, err := range out.Refused {
		s.log.Warn("the tick could not resume a pause",
			"process", orchestratorProcessName, "orchestrator", s.id, "error", oneLine(err.Error()))
	}
}
