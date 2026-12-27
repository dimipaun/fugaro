package cli

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	accesslib "github.com/dimipaun/fugaro/internal/access"
	"github.com/dimipaun/fugaro/internal/agent"
	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/backend/docker"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

// logsLookback is how far before the launch logs reads: the launch time is
// the CLI's clock, the entries' timestamps Cloud Run's.
const logsLookback = time.Minute

type logsOptions struct {
	cloud          cloudOptions
	follow, asJSON bool
	url            bool
}

// logLine is one entry as logs --json prints it.
type logLine struct {
	Time     time.Time `json:"time"`
	Severity string    `json:"severity"`
	Stage    string    `json:"stage,omitempty"`
	Stream   string    `json:"stream,omitempty"`
	Event    string    `json:"event,omitempty"`
	Message  string    `json:"message"`
}

func newLogsCmd() *cobra.Command {
	var o logsOptions
	cmd := &cobra.Command{
		Use:   "logs RUN",
		Short: "Print a run's logs from Cloud Logging",
		Long: "Print the logs of RUN (a run ID, <repo-slug>/<run-id>, or the last four or\n" +
			"more characters of a run ID), oldest first.\n\n" +
			"With -f, keep printing until the execution ends and its logs settle. Every\n" +
			"line is redacted of the credentials in this environment, on top of the\n" +
			"runner's own redaction.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return runLogs(cmd, &o, args[0]) },
	}
	f := cmd.Flags()
	f.BoolVarP(&o.follow, "follow", "f", false, "keep printing new entries until the execution ends")
	f.BoolVar(&o.asJSON, "json", false, "print one JSON object per entry")
	f.BoolVar(&o.url, "url", false, "print the execution's Cloud console link instead of the logs")
	addCloudFlags(cmd, &o.cloud)
	return cmd
}

func runLogs(cmd *cobra.Command, o *logsOptions, ref string) error {
	if o.url && (o.follow || o.asJSON) {
		return userErr("--url prints only the link: it doesn't go with --follow or --json")
	}
	ctx := cmd.Context()
	env, err := openCloud(ctx, o.cloud)
	if err != nil {
		return err
	}
	defer env.Close()
	s, l, _, err := locateLaunched(ctx, env, ref, resolveRunOpts(cmd, o.asJSON))
	if err != nil {
		return err
	}
	// The role check (plan task RS6a) is after the run is located — the run's own
	// task names the repository the roles are held in, and only the located run
	// has it — and before a line of the run's output is printed: D1586's read
	// half, which leaves a reader to the runs and logs of its own repositories.
	// --url is refused with it: the console link is a read of the same run.
	if err := requireRunAccess(ctx, env, accesslib.ActionViewRepo, s, "nothing was read"); err != nil {
		return err
	}
	// Docker's logs are on the machine that launched the run (D4530).
	be := env.be
	if m, ok := localMachine(env, l.Execution); ok && m == localMachineName() {
		if o.url {
			return userErr("a local run has no console link")
		}
		be, err = env.checkedBackend(ctx, l.Execution, s.Slug(), s.RunID())
		if errors.Is(err, backend.ErrNotFound) {
			// The kept log is read by the container's name, which the run's
			// own objects wrote: only this run's is printed.
			local := env.dockerBackend(docker.Options{})
			if !strings.HasSuffix(l.Execution, "/containers/fugaro-"+s.RunID()) || !local.HasKeptLog(l.Execution) {
				return userErr("run %s has ended, and no log of it was kept", task.ShortRun(s.RunID()))
			}
			be, err = local, nil
		}
		if err != nil {
			return remote(err)
		}
	} else if ok {
		msg := fmt.Sprintf("run %s is on machine %s; its logs are only there", task.ShortRun(s.RunID()), m)
		if o.url {
			return userErr("%s", msg)
		}
		w := cmd.OutOrStdout()
		if o.asJSON {
			// stdout carries log entries only.
			w = cmd.ErrOrStderr()
		}
		_, err := fmt.Fprintln(w, msg)
		return err
	}
	if o.url {
		if l.LogURL == "" {
			return userErr("no console link was recorded for this run's execution")
		}
		_, err := fmt.Fprintln(cmd.OutOrStdout(), oneLine(l.LogURL))
		return err
	}
	red := agent.RedactFunc(cliSecrets(os.Getenv)) // forms built once per command
	out := cmd.OutOrStdout()
	n := 0
	err = be.Logs(ctx, logQuery(l, o.follow), func(e backend.LogEntry) error {
		n++
		return printLogEntry(out, redactEntry(e, red), o.asJSON)
	})
	if err != nil && !(o.follow && errors.Is(err, context.Canceled)) {
		return remote(fmt.Errorf("reading the logs: %w", err))
	}
	if err == nil && n == 0 {
		emptyViewHint(cmd.ErrOrStderr(), env, l.LogURL)
	}
	return nil
}

// emptyViewHint says, when a read through the Fugaro log view found
// nothing, that a run from before log isolation logged only to _Default,
// which the view doesn't cover. url, when known, is the execution's Cloud
// console link, named so the hint points somewhere that still has the logs.
func emptyViewHint(w io.Writer, env *cloudEnv, url string) {
	if env.lc.LogView == "" {
		return
	}
	msg := "note: no log entries in the Fugaro log view. A run from before log isolation logged only to the project's _Default bucket, which fugaro logs and diagnose no longer read; the Cloud Run console's page for its execution shows them."
	if url != "" {
		msg += " The Cloud console's page for this execution: " + oneLine(url)
	}
	fmt.Fprintln(w, msg)
}

// logQuery reads l's execution from shortly before its launch.
func logQuery(l *runstore.Launch, follow bool) backend.LogQuery {
	q := backend.LogQuery{Execution: l.Execution, Follow: follow}
	if !l.LaunchedAt.IsZero() {
		q.Since = l.LaunchedAt.Add(-logsLookback)
	}
	return q
}

// locateLaunched resolves ref and returns its store, its launch as the
// views see it (ownerLaunch) and its "<slug>/<run-id>". A run that never
// launched is a user error.
//
// ref is what resolveRun accepts: a full run ID, <slug>/<run-id>, or the last
// four or more characters of one (D1701). o is the command's own streams and
// its --json, which is what tells a collision at a person's terminal from one
// nobody can be asked about (D1700).
func locateLaunched(ctx context.Context, env *cloudEnv, ref string, o resolveRunOptions) (*runstore.Store, *runstore.Launch, string, error) {
	slug, id, err := resolveRun(ctx, env, ref, o)
	if err != nil {
		return nil, nil, "", err
	}
	s := runstore.Open(env.bucket.Bucket, slug, id)
	l, err := viewLaunch(ctx, env, s, id)
	if errors.Is(err, errExecutionGone) {
		return nil, nil, "", userErr("%v", err)
	}
	if err != nil {
		return nil, nil, "", err
	}
	if l == nil || l.Execution == "" {
		return nil, nil, "", userErr("run %s was never launched (see fugaro run --retry %s, which takes its full ID)", task.ShortRun(slug+"/"+id), oneLine(slug+"/"+id))
	}
	return s, l, slug + "/" + id, nil
}

// ownerLaunch is the run's launch as the views must see it: the
// execution result.json names, when set, since that is the one that owns
// the run (after a double launch, launch.json may name the duplicate);
// else launch.json's. nil means never launched. Unlike
// existingLaunch it never writes: it serves read-only views. An execution
// that is not the run's own is an error, never followed: the run's service
// account can write the objects that name it, and on a shared job
// (design §4.1) the FUGARO_RUN the execution reports is what says whose it
// is.
//
// An execution Cloud Run no longer has is tolerated here: cancel, the one
// caller, has nothing to act on then. A view that reads the execution's logs
// uses viewLaunch instead.
func ownerLaunch(ctx context.Context, env *cloudEnv, s *runstore.Store, id string) (*runstore.Launch, error) {
	return launchOf(ctx, env, s, id, false)
}

// viewLaunch is ownerLaunch for the views that read the execution's logs
// (logs, diagnose): it refuses, with errExecutionGone, an execution Cloud Run
// no longer has. Such an execution reports no FUGARO_RUN, so nothing the
// runner or the launcher verified says it is the run's — only the run's own
// objects name it, and the run's service account can write those. Its logs
// can outlive it in the log bucket, and on a shared job (or naming another
// repository's job) they are another run's: following it would print them
// (review D1 of #460). Cloud Run and the log bucket both keep 30 days, so a
// run old enough to have lost its execution has lost its logs too.
func viewLaunch(ctx context.Context, env *cloudEnv, s *runstore.Store, id string) (*runstore.Launch, error) {
	return launchOf(ctx, env, s, id, true)
}

// localMachine is the machine a docker-local execution of the configured
// region is on.
func localMachine(env *cloudEnv, execution string) (string, bool) {
	id, err := backend.DockerLocalCodec().ParseInRegion(execution, env.lc.Region)
	return id.Job, err == nil
}

// errExecutionGone marks viewLaunch's refusal of an execution the backend no
// longer has.
var errExecutionGone = errors.New("its execution no longer exists (Cloud Run keeps an execution 30 days), so the FUGARO_RUN it reported cannot be checked and its logs are not read")

func launchOf(ctx context.Context, env *cloudEnv, s *runstore.Store, id string, mustExist bool) (*runstore.Launch, error) {
	l, err := absent(s.ReadLaunch(ctx))
	if err != nil {
		return nil, remote(err)
	}
	rec, err := absent(s.ReadRecord(ctx))
	if err != nil {
		return nil, remote(err)
	}
	owner := l
	// The run can write its record: where either side is local it never renames
	// the execution, which would take cancel's hand off the real one.
	forged := false
	if rec != nil && l != nil && l.Execution != "" {
		_, was := localMachine(env, l.Execution)
		_, is := localMachine(env, rec.Execution)
		forged = (is || was) && !backend.SameExecution(rec.Execution, l.Execution)
	}
	if rec != nil && rec.Execution != "" && !forged {
		o := runstore.Launch{Version: 1, RunID: id, LaunchedAt: rec.StartedAt}
		if l != nil {
			o = *l
		}
		o.Execution = rec.Execution
		owner = &o
	}
	if owner == nil || owner.Execution == "" {
		return owner, nil
	}
	// No backend can report a docker-local execution, so a view takes its name
	// as it stands and reads nothing by it. cancel still goes through the check.
	if _, ok := localMachine(env, owner.Execution); ok && mustExist {
		return owner, nil
	}
	x, err := env.checkExecution(ctx, nil, owner.Execution, s.Slug(), id)
	if err != nil {
		return nil, remote(fmt.Errorf("run %s/%s: %w: %w", s.Slug(), id, errNotFollowing, err))
	}
	if x == nil && mustExist {
		return nil, fmt.Errorf("run %s/%s: %w", s.Slug(), id, errExecutionGone)
	}
	return owner, nil
}

// errNotFollowing marks ownerLaunch's refusal of an execution the run's
// objects name but checkExecution won't follow (another job, another
// region).
var errNotFollowing = errors.New("not following its execution")

// cliSecrets are the credential values in the CLI's own environment, the
// platform's reserved secrets' variables, which the runner redacts too.
// The CLI never sees a run's other secrets; the runner redacted those
// before publishing, so this is defence in depth.
func cliSecrets(getenv func(string) string) []string {
	var out []string
	for _, name := range config.ReservedSecrets {
		if v := getenv(name); v != "" {
			out = append(out, v)
		}
	}
	slices.Sort(out)
	return out
}

// redactEntry redacts e's message and the string fields logs prints with
// red, an agent.RedactFunc built once per command.
func redactEntry(e backend.LogEntry, red func(string) string) logLine {
	field := func(k string) string {
		s, _ := e.Fields[k].(string)
		return red(s)
	}
	return logLine{Time: e.Time, Severity: red(e.Severity), Stage: field("stage"),
		Stream: field("stream"), Event: field("event"), Message: red(e.Message)}
}

// printLogEntry prints l as one JSON line, or as
// "15:04:05 INFO    [implement/agent] message".
func printLogEntry(w io.Writer, l logLine, asJSON bool) error {
	if asJSON {
		data, err := json.Marshal(l)
		if err != nil {
			return err
		}
		_, err = fmt.Fprintf(w, "%s\n", data)
		return err
	}
	_, err := fmt.Fprintln(w, humanLogLine(l))
	return err
}

// humanLogLine is l as logs prints it, in local time.
func humanLogLine(l logLine) string {
	tag := l.Stage
	if l.Stream == "agent" || l.Stream == "verify" {
		if tag == "" {
			tag = l.Stream
		} else {
			tag += "/" + l.Stream
		}
	}
	if tag != "" {
		tag = "[" + tag + "] "
	}
	sev := l.Severity
	if sev == "" {
		sev = "DEFAULT"
	}
	// A message's own newlines are indented, so it can't forge an entry.
	msg := strings.ReplaceAll(multiLine(l.Message), "\n", "\n    ")
	return fmt.Sprintf("%s %-7s %s%s", l.Time.Local().Format("15:04:05"), oneLine(sev), oneLine(tag), msg)
}
