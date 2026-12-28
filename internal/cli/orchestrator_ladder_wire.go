package cli

import (
	"context"
	crand "crypto/rand"
	"errors"
	"fmt"
	"time"

	"github.com/dimipaun/fugaro/internal/escalation"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
)

// orchestratorLadderSeams is the escalation ladder, and the zero value, which
// walks nothing, unless escalation.enabled is on.
func orchestratorLadderSeams(d *orchestratorDaemon) orchestrator.LadderSeams {
	if !d.lc.EscalationEnabled() {
		return orchestrator.LadderSeams{}
	}
	if orchestratorIdentityOf(d.lc).none() {
		fmt.Fprintf(d.warn, "orchestrator %s: escalation.enabled is on, but with no orchestrator identity no ladder runs: run `fugaro update`\n", safetext.Field(d.id))
		return orchestrator.LadderSeams{}
	}
	return orchestratorLadderOver(d, orchestratorTriageSeams(d).Read.(*orchestratorTriage))
}

// orchestratorLadderOver is the ladder over one bucket, database and host.
func orchestratorLadderOver(d *orchestratorDaemon, t *orchestratorTriage) orchestrator.LadderSeams {
	reader := orchestratorLadderReader{t}
	merge := orchestratorLadderMerge{reader}
	launcher := &orchestratorLadderLauncher{base: d.launcher, merge: merge}
	return d.breakers.Ladder(orchestrator.LadderSeams{
		Enabled: func() (bool, error) {
			lc, err := merge.freshLocal()
			return err == nil && lc.EscalationEnabled(), err
		},
		Thresholds: d.lc.EscalationThresholds(),
		Read:       reader,
		Launch:     launcher,
		Comment:    reader,
		Engines:    reader,
		Log:        reader,
		Beyond:     orchestratorLadderBeyond(d, reader, launcher, reader),
	})
}

// orchestratorLadderBeyond is rungs 3 and 4. The seams are built per item,
// because the host is the item's repository's.
func orchestratorLadderBeyond(d *orchestratorDaemon, reader orchestratorLadderReader, launch orchestrator.LadderLauncher, comment orchestrator.LadderCommenter) orchestrator.LadderBeyond {
	merge := orchestratorLadderMerge{reader}
	return func(ctx context.Context, item orchestrator.WorkItem, step escalation.Step, reason escalation.Reason, read orchestrator.LadderReading) (orchestrator.LadderAct, error) {
		// The switch is read again here: turning it off stops a running daemon
		// from launching a judge or merging. A file that cannot be read holds
		// every draft, and MergeAt refuses on it.
		lc, err := merge.freshLocal()
		if err == nil && !lc.EscalationEnabled() {
			return orchestrator.LadderIdle, nil
		}
		repo, _, _, err := reader.ladderPR(ctx, item)
		if err != nil {
			return orchestrator.LadderIdle, err
		}
		host, err := reader.provider(ctx, repo)
		if err != nil {
			return orchestrator.LadderIdle, err
		}
		seams := d.breakers.Beyond(orchestrator.BeyondSeams{
			Read:        switchedMergeReader{merge},
			Host:        host,
			Node:        ladderNode{d},
			Launch:      launch,
			Comment:     comment,
			Log:         reader,
			Notify:      d.desktop,
			Now:         d.db.ServerNow,
			Mint:        func(now time.Time) (string, error) { return task.NewRunID(now, crand.Reader) },
			ReadyDrafts: lc != nil && lc.EscalationReadyDrafts(),
			Warn: func(err error) {
				fmt.Fprintf(d.warn, "orchestrator %s: the ladder: %s\n", safetext.Field(d.id), safetext.OneLine(err.Error()))
			},
		}, repo)
		return seams.Beyond()(ctx, item, step, reason, read)
	}
}

// switchedMergeReader reads the switch once more after everything the gate
// judges, so a merge follows the reading only where it is still on.
type switchedMergeReader struct{ orchestratorLadderMerge }

func (r switchedMergeReader) MergeAt(ctx context.Context, item orchestrator.WorkItem, head string) (orchestrator.MergeReading, error) {
	read, err := r.orchestratorLadderMerge.MergeAt(ctx, item, head)
	if err != nil {
		return read, err
	}
	lc, err := r.freshLocal()
	if err != nil {
		return orchestrator.MergeReading{}, err
	}
	if !lc.EscalationEnabled() {
		return orchestrator.MergeReading{}, errors.New("escalation.enabled is off")
	}
	return read, nil
}

// ladderNode is the state node as rung 3 writes it: the daemon's own store,
// under its lease and the daemon's class.
type ladderNode struct{ d *orchestratorDaemon }

func (n ladderNode) State(ctx context.Context) (orchestrator.State, error) {
	s, _, err := n.d.node.Load(ctx)
	return s, err
}

func (n ladderNode) Apply(ctx context.Context, ops []orchestrator.Op) error {
	s, etag, err := n.d.node.Load(ctx)
	if err != nil {
		return err
	}
	now, ok := n.d.db.ServerNow()
	if !ok {
		return orchestrator.ErrNoServerTime
	}
	next, err := orchestrator.Apply(s, orchestrator.Patch{BaseRev: s.Rev, Ops: ops}, orchestrator.Actor{Class: orchestrator.Daemon, Now: now})
	if err != nil {
		return err
	}
	return n.d.node.Save(ctx, next, etag)
}
