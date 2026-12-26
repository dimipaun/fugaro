package cli

// `fugaro resume RUN` (contract-pause "Resuming"): a pause's own launcher starts
// the run that continues it, by hand, when the resident orchestrator is not
// there to do it.
//
// WHY THIS EXISTS. A pause waits for the orchestrator's tick, and on 2026-12-06
// fifteen of them stood for hours because the daemon was down: nothing a person
// or an agent could run would resume one — `fugaro run --pr` continues the
// branch without the saved session and leaves the pause node standing — and only
// the orchestrator's identity is admitted a resume (D3186). This command is the
// way out, and it is the launcher's own: the credentials service holds the
// caller's principal to the launcher it recorded for that run's pause, and every
// rule the orchestrator's resume applies applies here too (contract-pause).
//
// IT ASKS FOR NOTHING AND WAITS ON NO INPUT (the no-prompt policy): the run is
// named on the command line, and a name that matches several runs is refused
// with the full IDs to paste rather than asked about. An ending that names
// several runs is refused for the same reason `--json` refuses to choose.
//
// THE LAUNCH IS `fugaro run`'s OWN PATH. The paused run's stored task is read
// back with the command's --retry reader (retrySpec), the resumed run's task is
// derived from it and stored under the pause's one run ID (prepareResume, shared
// with the orchestrator's resume), and the run is started by the command's
// claim, mint and job execution (launchRun) — the same three steps the orchestrator's resume takes
// (orchestrator_pause.go), so the two cannot come apart. What this file adds is
// the launcher's own identity where the daemon presents the orchestrator's: the
// slip asks the manual resume route, and the identity ticket carries no resume
// reference, because the ticket route admits that reference to the
// orchestrator's class alone (D3189).

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/report"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/safetext"
	"github.com/dimipaun/fugaro/internal/task"
)

// resumeOptions is `fugaro resume`'s own flags.
type resumeOptions struct {
	cloud  cloudOptions
	asJSON bool
}

func newResumeCmd() *cobra.Command {
	var o resumeOptions
	cmd := &cobra.Command{
		Use:   "resume RUN",
		Short: "Resume a paused run yourself, when the orchestrator will not",
		Long: "Resume RUN (a full run ID, a <repo-slug>/<run-id> pair, or an ending of at\n" +
			"least " + fmt.Sprint(task.MinEnding) + " characters).\n\n" +
			"A run suspends itself on a dependency and pauses until its resume time, when\n" +
			"the resident orchestrator starts the run that continues it. resume does that\n" +
			"by hand: it starts the same run the orchestrator would, continuing the same\n" +
			"chain, the same branch and the same pull request, drawing on the credentials\n" +
			"your own pool resolves.\n\n" +
			"Only the launcher of the paused run may resume it, and this command presents\n" +
			"your own identity exactly as fugaro cancel does: the credentials service holds\n" +
			"it to the launcher it recorded for that run's pause. A pause whose resume time\n" +
			"has not come yet is refused, and the refusal names the instant, and so is one\n" +
			"you cancelled. A resume that failed is tried again as the same run, and one\n" +
			"that already started is named and not started twice.\n\n" +
			"resume asks for nothing and waits on no input: a RUN that matches several runs\n" +
			"is refused with the full IDs to paste.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			env, err := openCloud(cmd.Context(), o.cloud)
			if err != nil {
				return err
			}
			defer env.Close()
			openRep := func() (*report.Reporter, report.Sink) { return reporterFor(cmd, "resume", nil) }
			return resumeRun(cmd.Context(), env, &o, args[0], cmd.OutOrStdout(), cmd.ErrOrStderr(), openRep)
		},
	}
	f := cmd.Flags()
	f.BoolVar(&o.asJSON, "json", false, "print the new run's id as JSON")
	addCloudFlags(cmd, &o.cloud)
	return cmd
}

// resumeRun is resume's flow against env: resolve the run, read its pause,
// derive the resumed run's task from the paused run's own, and start it.
//
// newRep is how the command's reporter is opened, nil for a caller that drives
// the flow directly. It opens where the resumed run's own work does — the same
// place `fugaro run` opens its own (run.go) — so every refusal above it keeps
// no log and the launch a person asked for has one.
func resumeRun(ctx context.Context, env *cloudEnv, o *resumeOptions, arg string, out, errOut io.Writer, newRep reporterOpener) (err error) {
	var (
		step *report.Step
		rep  *report.Reporter
		sink report.Sink
	)
	defer func() {
		if step != nil {
			if err != nil {
				step.Failed(err, nil)
			}
			rep.Summary()
		}
		if sink != nil {
			_ = sink.Close()
		}
	}()
	ctx = withServiceReadCache(ctx)
	slug, id, err := resolveRun(ctx, env, arg, resolveRunOptions{
		out: out, errOut: errOut, asJSON: o.asJSON, noAsk: true,
	})
	if err != nil {
		return err
	}
	rec, err := runstore.Open(env.bucket.Bucket, slug, id).ReadRecord(ctx)
	if err != nil {
		return remote(fmt.Errorf("reading runs/%s/%s/result.json: %w", safetext.Field(slug), safetext.Field(id), err))
	}
	if rec == nil || rec.Status != runstore.StatusPaused {
		return userErr("run %s/%s is not paused, so there is nothing to resume: a run that is going, ended or was cancelled is not one a resume continues", safetext.Field(slug), task.ShortRun(id))
	}
	// The instant the pause is due at is the service's own record and the state
	// node carries it; read here only so an early ask is refused before
	// anything is launched, with the instant to wait for. A node this CLI
	// cannot read is no refusal: the service is the authority, and its own
	// refusal is what the caller then reads.
	at, ok := resumeInstant(ctx, env, slug, id, errOut)
	if ok && time.Now().UTC().Before(at) {
		return userErr("the pause of %s/%s is not due until %s; run this again then, or leave it to the orchestrator",
			safetext.Field(slug), task.ShortRun(id), at.UTC().Format(time.RFC3339))
	}
	_, ts, err := retrySpec(ctx, env, slug+"/"+id)
	if err != nil {
		return err
	}
	if ts == nil {
		return userErr("run %s/%s has no stored task, so there is nothing to continue", safetext.Field(slug), task.ShortRun(id))
	}
	next, started, err := prepareResume(ctx, env, slug, id, ts, rec, at, time.Now(), errOut)
	if err != nil {
		return err
	}
	// The launcher's own resume and not the daemon's: the slip asks the manual
	// resume route, and the identity ticket carries no resume reference, which
	// the ticket route admits to the orchestrator's class alone (D3189) — the
	// caller's authority for the resume is the pause's own launcher, which the
	// slip route checks against its own record.
	if newRep != nil && !started {
		// The reporter opens where the launch's own work does, once the paused
		// run's task is read back and the resumed one stored: every refusal
		// above it is answered before the run begins, and a resume that never
		// began keeps no log (D1352, D1354).
		rep, sink = newRep()
		out = loggedOut(out, sink)
		step = rep.Step("launch")
	}
	env.personResume = true
	res := launchResult{Run: slug + "/" + next.RunID, RunID: next.RunID, Branch: next.Branch, PR: next.PR, Status: "already-launched"}
	if !started {
		if res, err = launchResume(ctx, env, slug, &next, time.Now()); err != nil {
			return err
		}
	}
	if step != nil {
		step.Done(launchWhat(res))
	}
	if o.asJSON {
		doc := struct {
			Run       string `json:"run"`
			RunID     string `json:"run_id"`
			Resumes   string `json:"resumes"`
			Branch    string `json:"branch,omitempty"`
			PR        int    `json:"pr,omitempty"`
			Execution string `json:"execution,omitempty"`
			Status    string `json:"status,omitempty"`
		}{Run: res.Run, RunID: res.RunID, Resumes: id, Branch: res.Branch, PR: res.PR, Execution: res.Execution, Status: res.Status}
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(doc)
	}
	line := "resumed %s/%s as %s\n"
	if res.Status == "already-launched" {
		line = "%s/%s was already resumed as %s\n"
	}
	_, err = fmt.Fprintf(out, line, safetext.Field(slug), task.ShortRun(id), task.ShortRun(res.RunID))
	return err
}

// resumeInstant is when the pause is due, as the service's state node records
// it, and whether that node could be read at all. A node this CLI cannot read
// — no database, a failed read, a node the service has not written — is not an
// answer and not a refusal: the resume goes to the service, which holds the
// real one.
func resumeInstant(ctx context.Context, env *cloudEnv, slug, run string, warn io.Writer) (time.Time, bool) {
	_, db, err := budgetDBFor(ctx, env.lc)
	if err != nil {
		return time.Time{}, false
	}
	what, ok := pauseNode(ctx, db, slug, run, pauseWarn(warn))
	if !ok {
		return time.Time{}, false
	}
	return what.resumeAt, true
}
