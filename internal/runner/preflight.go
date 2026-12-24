package runner

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/failure"
	"github.com/dimipaun/fugaro/internal/logtail"
	"github.com/dimipaun/fugaro/internal/procgroup"
	"github.com/dimipaun/fugaro/internal/safetext"
)

// preflightTimeout bounds the whole list; a var so a test can shorten it.
var preflightTimeout = 5 * time.Minute

// preflightUndoTimeout bounds putting the checkout back, which outlives the
// run's own context and must not hold a cancelled run.
const preflightUndoTimeout = 2 * time.Minute

// errPreflightInterrupted is an execution stopped with no cancel marker.
var errPreflightInterrupted = errors.New(interruptedPrefix + " during preflight")

// preflight runs the project's and the workflow's preflight commands, so a
// broken environment ends the run before a model call is paid for
// (docs/preflight/spec.md).
func (r *run) preflight(ctx context.Context) error {
	if !r.codingRun() {
		return nil
	}
	items := r.cfg.Preflight(r.wf)
	if len(items) == 0 {
		return nil
	}
	head, ref, before, err := r.checkoutState(ctx)
	if err != nil {
		return fmt.Errorf("reading the checkout before the preflight: %w", err)
	}
	err = r.preflightItems(ctx, items)
	if errors.Is(err, errPreflightInterrupted) {
		// The container is going away, and the record's write must not wait
		// behind an undo nobody will read.
		return err
	}
	uctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), preflightUndoTimeout)
	defer cancel()
	if uerr := r.undoChanges(uctx, "preflight", head, ref, before); err == nil && uerr != nil {
		// An agent started here would commit what the commands left.
		err = fmt.Errorf("undoing the preflight's changes: %w", uerr)
	}
	if err != nil {
		return err
	}
	// Bootstrap's own check came before these commands.
	return r.repo.CheckConfig(uctx)
}

// preflightItems runs items in order under one deadline and stops at the first
// that fails.
func (r *run) preflightItems(ctx context.Context, items []config.PreflightCommand) error {
	deadline, cutByReserve := r.budget.StepDeadline(preflightTimeout)
	bound, cancel := context.WithDeadline(ctx, deadline)
	defer cancel()
	for _, item := range items {
		tail := logtail.New(logtail.DefaultLines, logtail.DefaultLineBytes)
		out := agent.NewRedactor(tail, r.secretList())
		code, runErr := procgroup.Run(bound, procgroup.Cmd{
			Name: "sh", Args: []string{"-c", item.Run}, Fence: r.childFence(), Dir: r.d.WorkDir,
			Env: r.stageVars(r.env, "preflight", ""), Stdout: out, Stderr: out, Grace: probeGrace,
		})
		out.Flush()
		if err := r.preflightStopped(ctx); err != nil {
			return err
		}
		// Redacted before it is clipped, so a cut never hides a secret from the redactor.
		command := clipRunes(safetext.OneLine(strings.TrimSpace(r.redact(item.Run))), 60)
		log := r.d.Log.With("source", item.Source, "command", command)
		var what string
		switch {
		case errors.Is(runErr, context.DeadlineExceeded) && cutByReserve:
			what = "was cut at the finalize reserve"
		case errors.Is(runErr, context.DeadlineExceeded):
			what = fmt.Sprintf("timed out after %s", preflightTimeout)
		case runErr != nil:
			what = "could not run: " + safetext.OneLine(r.redact(runErr.Error()))
		case code != 0:
			what = fmt.Sprintf("exited %d", code)
		default:
			log.Info("preflight command passed")
			continue
		}
		log.Warn("preflight command failed", "result", what, "tail", strings.Join(tail.Lines(), "\n"))
		msg := fmt.Sprintf(`%s preflight failed: "%s" %s`, item.Source, command, what)
		if last := probeLastLine(tail); last != "" {
			msg += ": " + clipRunes(last, 100)
		}
		return endClass{failure.PreflightFailed, errors.New(clipRunes(msg, 200))}
	}
	return nil
}

// preflightStopped is the halt, cancel or stopped execution that landed during
// a command and so wins over its result, or nil. The marker is read here
// because the watcher may not have polled since it was written.
func (r *run) preflightStopped(ctx context.Context) error {
	if err := r.haltedErr(); err != nil {
		return err
	}
	cctx, cancel := context.WithTimeout(context.WithoutCancel(ctx), statusCallTimeout)
	defer cancel()
	if marked, _ := r.d.Store.CancelRequested(cctx); marked || r.isCancelled() {
		return ErrCancelled
	}
	if ctx.Err() != nil {
		return errPreflightInterrupted
	}
	return nil
}
