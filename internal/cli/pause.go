package cli

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"time"

	"github.com/spf13/cobra"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/credsvc"
	"github.com/dimipaun/fugaro/internal/runmsg"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// pauseDefaultFor is how long a run stays paused when the launcher names
// neither an instant nor a length: an hour, which is long enough for the
// errand that made them stop it and short enough that a forgotten pause is
// resumed the same day.
const pauseDefaultFor = time.Hour

// pauseAskText is the message the run is sent. The runner reads a pause-flagged
// message as a stop and never hands its words to the agent, so this is what the
// run's own record shows a person reading the run back — and it names no
// instant, because the instant is not this command's to record on the run's
// side (D3189): the launcher gave it to the service, which is what resumes it.
const pauseAskText = "the run's launcher asked it to suspend itself"

type pauseOptions struct {
	cloud  cloudOptions
	until  string
	forDur string
	asJSON bool
}

// pauseResult is what pause reports: the instant the run is recorded to come
// back at — the service's own record of the launcher's ask — the message's
// number under the run, and the project it happened in.
type pauseResult struct {
	Project  string   `json:"project"`   // the Fugaro project
	Run      string   `json:"run"`       // "<repo-slug>/<run-id>"
	ResumeAt string   `json:"resume_at"` // when the credential service resumes it (RFC 3339, UTC)
	Seq      int      `json:"seq"`       // the number the message took
	Flags    []string `json:"flags,omitempty"`
}

func newPauseCmd() *cobra.Command {
	var o pauseOptions
	cmd := &cobra.Command{
		Use:   "pause RUN",
		Short: "Ask a running run to suspend itself",
		Long: "Ask RUN (a full run ID, or <repo-slug>/<run-id>) to suspend itself.\n\n" +
			"The run reads the ask at its next quiet point and then suspends exactly as\n" +
			"it does when a credential is exhausted: it saves its session, commits and\n" +
			"pushes the work in progress, tells the installation's credentials service\n" +
			"that it has saved, and ends paused. The resident orchestrator resumes it at\n" +
			"the instant this command records — one hour from now unless --until or --for\n" +
			"names another — as a new run that carries the paused one's session on.\n\n" +
			"Only the run's own launcher may ask: the credentials service holds the\n" +
			"caller it verifies to the launcher its launch recorded, and a stranger's ask\n" +
			"is refused. A run in a stage a resumed run cannot enter (finalize, writeback)\n" +
			"is refused with the stage named, and so are a run that has already ended and\n" +
			"one that is already paused, which its own instant resumes.\n\n" +
			"Given an ending (the last four or more characters of a run ID), pause asks\n" +
			"nothing: as cancel does, it looks the ending up among the active runs and\n" +
			"refuses with the full run IDs it names.\n\n" +
			"pause prints the instant the run is recorded to come back at and returns at\n" +
			"once; it never waits for the run to suspend, and what became of the ask is in\n" +
			"the run's own record.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error {
			env, err := openCloud(cmd.Context(), o.cloud)
			if err != nil {
				return err
			}
			defer env.Close()
			return pauseAskRun(cmd.Context(), env, &o, args[0], cmd.OutOrStdout(), cmd.ErrOrStderr())
		},
	}
	f := cmd.Flags()
	f.StringVar(&o.until, "until", "", "the instant the run should come back at, as an RFC 3339 time (default: one hour from now)")
	f.StringVar(&o.forDur, "for", "", "how long the run should stay paused, as a duration such as 90m or 4h")
	f.BoolVar(&o.asJSON, "json", false, "print the request's record as JSON")
	cmd.MarkFlagsMutuallyExclusive("until", "for") // one pause comes back at one instant
	addCloudFlags(cmd, &o.cloud)
	return cmd
}

// pauseWhen is the instant the run is asked back at: --until as an instant of
// its own, --for as a length from now, and pauseDefaultFor from now when the
// launcher names neither. The two flags together never reach here — the command
// refuses that itself — and an instant at or before now is left to the service,
// which has the clock this decision belongs to and says so in one sentence.
func pauseWhen(until, forDur string, now time.Time) (time.Time, error) {
	switch {
	case until != "":
		at, err := time.Parse(time.RFC3339, until)
		if err != nil {
			return time.Time{}, userErr("--until %q is not an instant: give one like 2026-12-06T22:00:00Z, RFC 3339 with an offset (or Z for UTC)", until)
		}
		return at.UTC(), nil
	case forDur != "":
		d, err := time.ParseDuration(forDur)
		if err != nil {
			return time.Time{}, userErr("--for %q is not a length of time: give one like 90m or 4h", forDur)
		}
		if d <= 0 {
			return time.Time{}, userErr("--for %q is not a length of time to stay paused for: nothing was paused", forDur)
		}
		return now.UTC().Add(d), nil
	}
	return now.UTC().Add(pauseDefaultFor), nil
}

// pauseAskRun is pause's flow against env: every refusal is made before anything
// is recorded, so a refused ask leaves both the run's prefix and the service's
// own record of it as they were. The order of the two writes is the load
// bearing part: the service holds the instant the run comes back at, and the
// run reads its ask minutes later, so the record must exist before the message
// does — a message whose instant was never recorded would reach /pause with
// nothing to honour it and end the run as a credential-starved one.
func pauseAskRun(ctx context.Context, env *cloudEnv, o *pauseOptions, ref string, out, errOut io.Writer) error {
	at, err := pauseWhen(o.until, o.forDur, time.Now())
	if err != nil {
		return err
	}
	// resolveRun's active-only reading, exactly as cancel and tell take it
	// (D1710): an ending never yields a run here either, so no run is paused by
	// a name that could mean another one.
	slug, id, err := resolveRun(ctx, env, ref, resolveRunOptions{out: out, errOut: errOut, asJSON: o.asJSON, activeOnly: true})
	if err != nil {
		return err
	}
	runRef := slug + "/" + id
	s := runstore.Open(env.bucket.Bucket, slug, id)
	// The launcher's act, on the role cancel takes (D3197, D1587): a pause ends
	// nothing, but it stops a run working, so it is an operator's call and not
	// a viewer's. The check is the CLI's and advisory (F22): what makes a
	// stranger's ask miss is the credentials service's own comparison, at the
	// /pause the run later makes, against the launcher the run's slip carries.
	if err := requireRunAccess(ctx, env, accesslib.ActionCancel, s, "nothing was paused"); err != nil {
		return err
	}
	rec, err := absent(s.ReadRecord(ctx))
	switch {
	case err != nil && corruptObject(err):
		return userErr("%s's record cannot be read (%s), so whether it could suspend cannot be told; nothing was paused. Check fugaro diagnose %s", task.ShortRun(runRef), oneLineCLI(err.Error()), task.ShortRun(runRef))
	case err != nil:
		return remote(err)
	case rec == nil:
		return userErr("%s has no run record yet: it is bootstrapping, or it ended without writing one, and neither suspends. Nothing was paused; check fugaro runs show %s and try again if it is only just starting", task.ShortRun(runRef), task.ShortRun(runRef))
	case rec.Status == runstore.StatusPaused:
		// The status is checked before hasFinalized, which is true of a pause
		// too: a pause is not an ending, and its own instant resumes it.
		return userErr("%s is already paused: it is resumed at the instant its launcher recorded, and a second ask is not a second pause. Nothing was paused", task.ShortRun(runRef))
	case hasFinalized(rec):
		return userErr("%s has finished (%s), so there is no stage left to suspend: a run is paused while it works, and a run that is over is not resumed. Nothing was paused", task.ShortRun(runRef), tellRunState(rec))
	case !config.IsResumableStage(rec.Stage):
		// The set is the runner's own (resumeStage): a pause records the stage a
		// resumed run enters, so a pause in a stage no resumed run can enter
		// would leave a record nothing picks up (R18).
		return userErr("%s is in stage %s, which cannot suspend: a resumed run cannot enter it, so the pause would leave a record nothing picks up. Nothing was paused; a run in finalize or writeback is stopped with fugaro cancel %s", task.ShortRun(runRef), pauseStageName(rec.Stage), task.ShortRun(runRef))
	case rec.Messages == nil:
		return userErr("%s's runner does not read messages; it started before Fugaro %s, whose job images carry the channel a pause travels on. Nothing was paused: an operator runs fugaro update, and a run launched after that reads one", task.ShortRun(runRef), messagesSince)
	case !rec.Messages.Accepting:
		return userErr("%s reads no messages: its recipe has no coder stage to carry one (finding F24). Nothing was paused", task.ShortRun(runRef))
	}
	m := rec.Messages
	// F25, and before the service is asked: a runner that does not honour the
	// pause flag would take the message as ordinary text, and recording the
	// instant first would leave a request nothing ever meets — a record that
	// outlives the run it was about.
	if !slices.Contains(m.Flags, runmsg.FlagPause) {
		return userErr("%s's runner does not honour a pause (its record lists %s), so the message would reach the agent as ordinary text. Nothing was paused; an operator runs fugaro update, and a run launched after that honours it", task.ShortRun(runRef), tellFlagsList(m.Flags))
	}
	if format := m.Format; format < 1 || format > runmsg.Format {
		return userErr("%s reads message format %d, and this build writes format %d: nothing was paused. Run fugaro update; a CLI older than the run's runner is refused here rather than writing a message the runner would not read", task.ShortRun(runRef), format, runmsg.Format)
	}
	// The launcher's ask, recorded by the service: its own verified record of
	// who asked and the instant they want the run back at (PR22). The run's job
	// contributes neither, and the run never reads the instant.
	serviceURL, err := pauseRouteServiceURL(ctx, o.cloud, "paused")
	if err != nil {
		return err
	}
	if err := pauseRequestDo(ctx, serviceURL, credsvc.PauseRequestCall{Slug: slug, Run: id, ResumeAt: at.UnixMilli()}); err != nil {
		return err
	}
	// The sender's name is display only and self-declared (D2940), as it is for
	// tell, and the text is the record's own line rather than the agent's.
	me, _ := env.lc.Me(ctx)
	seq, err := runmsg.Put(ctx, env.bucket, slug, id, runmsg.Message{
		Version: m.Format,
		SentBy:  me,
		Flags:   []string{runmsg.FlagPause},
		Text:    pauseAskText,
	})
	if err != nil {
		return tellPutErr(runRef, err)
	}
	return printPause(out, o, pauseResult{
		Project:  env.lc.Name,
		Run:      runRef,
		ResumeAt: at.UTC().Format(time.RFC3339),
		Seq:      seq,
		Flags:    []string{runmsg.FlagPause},
	})
}

// pauseRequestOver is the call the launcher's own pause makes through the
// credentials service's pause-request route.
func pauseRequestOver(ctx context.Context, serviceURL string, req credsvc.PauseRequestCall) error {
	return pauseRouteOver(ctx, serviceURL, pauseRequestRoute, req)
}

// pauseRequestDo is the one seam the launcher's pause goes through, and it is a
// package variable for the reason cancelPauseDo is: no test mints an identity
// token or reaches a service.
var pauseRequestDo = func(ctx context.Context, serviceURL string, req credsvc.PauseRequestCall) error {
	return pauseRequestOver(ctx, serviceURL, req)
}

// pauseRequestRoute is that route (PR22), beside pauseCancelRoute.
var pauseRequestRoute = pauseRoute{
	path:  credsvc.PauseRequestPath,
	route: "pause request",
	what:  "your run is asked to pause",
}

// pauseStageName is the stage a refusal names: the record's own word, or
// "bootstrap" for a run that has not entered one yet, so the sentence reads as
// a stage either way.
func pauseStageName(stage string) string {
	if stage == "" {
		return "bootstrap"
	}
	return stage
}

// printPause writes what pause reports. The human line names the run the way
// every surface shows it (D1705); the JSON keeps the whole
// "<slug>/<run-id>".
func printPause(w io.Writer, o *pauseOptions, r pauseResult) error {
	if o.asJSON {
		data, err := json.Marshal(r)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "%s\n", data)
		return err
	}
	_, err := fmt.Fprintf(w, "asked %s to pause: it suspends itself at its next quiet point and is resumed at %s. It is not waited for; fugaro diagnose %s reads back what became of it\n",
		task.ShortRun(oneLine(r.Run)), r.ResumeAt, task.ShortRun(oneLine(r.Run)))
	return err
}
