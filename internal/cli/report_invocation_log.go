package cli

import (
	"context"
	"fmt"
	"io"
	"os"
	"runtime"
	"strconv"
	"strings"
	"sync/atomic"
	"time"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/backend"
	"github.com/dimipaun/fugaro/internal/config"
	"github.com/dimipaun/fugaro/internal/redact"
	"github.com/dimipaun/fugaro/internal/report"
)

// InvocationLog is the root's log of one invocation. A nil one is "no log".
type InvocationLog struct {
	sink *invocationSink
	err  io.Writer
}

// activeInvocationSink is what openReporter and the pre-run discard.
var activeInvocationSink atomic.Pointer[invocationSink]

// secretFlags hold a secret as their value; their argv value is never logged.
// TestSecretValuedFlagsAreRedactedInArgv holds this to the command tree.
var secretFlags = map[string]bool{"assertion-key": true, "token": true, "secret": true}

// headerProjectTimeout bounds the header's git read: a stuck git costs the
// project line, never the command.
var headerProjectTimeout = 2 * time.Second

const redactedArg = "<redacted>"

// OpenInvocationLog opens the log of the command args resolve to, behind the
// redacting sink, and points the root's output at it. It opens nothing for the
// root itself, an unresolved command, the no-log set or a job platform. A log
// that cannot be opened costs one line on stderr and never the command.
func OpenInvocationLog(root *cobra.Command, args []string) *InvocationLog {
	if backend.OnPlatform(os.Getenv) {
		return nil
	}
	cmd, _, err := root.Find(args)
	if err != nil || cmd == nil || cmd == root {
		return nil
	}
	path := strings.TrimPrefix(cmd.CommandPath(), root.Name()+" ")
	if _, no := noLogCommands[path]; no {
		return nil
	}
	file, err := report.OpenLog(strings.ReplaceAll(path, " ", "-"), os.Getenv, runtime.GOOS, time.Now, nil)
	if err != nil {
		fmt.Fprintln(os.Stderr, "fugaro: no command log kept: the state directory is not usable")
		return nil
	}
	cwd, _ := os.Getwd()
	project := ""
	ctx, cancel := context.WithTimeout(context.Background(), headerProjectTimeout)
	if lc := selectedProjectConfigReadOnly(ctx); lc != nil {
		project = logQuote(lc.Name)
	}
	cancel()
	// Past the filter: argv is redacted here, and the sink ends at its first Raw.
	_, _ = io.WriteString(file, report.InvocationHeader(Version, redactArgv(args), logQuote(cwd), project))
	s, out, errw := newInvocationSink(file)
	root.SetOut(newTermTee(root.OutOrStdout(), out))
	errTee := newTermTee(root.ErrOrStderr(), errw)
	root.SetErr(errTee)
	activeInvocationSink.Store(s)
	return &InvocationLog{sink: s, err: errTee}
}

// Finish prints the failure line and the update nag through the log, then ends
// it with the exit line, and returns the exit code. The exit line goes through
// Raw, which flushes both streams' partial lines first and ends them.
func (l *InvocationLog) Finish(cmd *cobra.Command, err error) int {
	var w io.Writer = os.Stderr
	if l != nil {
		w = l.err
	}
	PrintFailure(w, err)
	WarnUpdateAvailable(cmd)
	code := ExitCode(err)
	if l != nil {
		l.sink.Raw(report.ExitLine(code))
		_ = l.sink.Close()
		activeInvocationSink.CompareAndSwap(l.sink, nil)
	}
	return code
}

// discardInvocationLog removes the root log; a run that reaches its own
// reporter log keeps that one alone. Idempotent.
func discardInvocationLog() {
	if s := activeInvocationSink.Load(); s != nil {
		s.Discard()
	}
}

// discardForNoLogFlags drops the log when a streaming flag of noLogFlags is on,
// read from the parsed value so `--follow=false` keeps it.
func discardForNoLogFlags(cmd *cobra.Command) {
	path := strings.TrimPrefix(cmd.CommandPath(), cmd.Root().Name()+" ")
	for key := range noLogFlags {
		if i := strings.LastIndex(key, " --"); key[:i] == path && boolFlag(cmd, key[i+3:]) {
			discardInvocationLog()
		}
	}
}

// urlFlags are the flags whose value is a URL a person may have typed userinfo
// into: the pattern pass below cannot tell every shape of one from text.
var urlFlags = map[string]bool{
	"base-url": true, "exchange-url": true, "budget-identity-url": true,
	"bitbucket-api-root": true, "remove-bitbucket-api-root": true,
	"service-address": true, "issuer": true, "remote": true,
}

// redactArgv hides what argv cannot show: the value of a secret flag, and the
// value of an --env pair, whatever shape it has; the pattern pass takes the
// rest. Elements with whitespace or control characters are quoted, so no
// argument can forge a line of the log.
func redactArgv(argv []string) []string {
	out := make([]string, 0, len(argv))
	var next string // the flag whose value is the next element
	var nextURL bool
	var secrets, set bool // past `secrets` or `creds`, and past their `set`
	for _, a := range argv {
		switch {
		case set && !strings.HasPrefix(a, "-"):
			// A value typed where a NAME belongs; the step's own line names the secret.
			a, next, nextURL = redactedArg, "", false
		case secrets && a == "set":
			set = true
		case a == "secrets" || a == "creds":
			secrets = true
		case nextURL:
			a, nextURL = config.RedactURLQuery(a), false
		case next == "env":
			a, next = envPlaceholder(a), ""
		case next != "":
			a, next = redactedArg, ""
		case strings.HasPrefix(a, "--"):
			name, val, has := strings.Cut(a[2:], "=")
			switch {
			case secretFlags[name] && has:
				a = "--" + name + "=" + redactedArg
			case urlFlags[name] && has:
				a = "--" + name + "=" + config.RedactURLQuery(val)
			case urlFlags[name]:
				nextURL = true
			case name == "env" && has:
				a = "--env=" + envPlaceholder(val)
			case secretFlags[name] || name == "env":
				next = name
			}
		}
		// A URL anywhere else (a positional argument, --repo=, a one-dash typo of a
		// flag) loses its userinfo too; an email has no "://" and is kept.
		a = config.RedactURLArg(a)
		out = append(out, logQuote(redact.Text(a, nil)))
	}
	return out
}

func envPlaceholder(kv string) string {
	k, _, _ := strings.Cut(kv, "=")
	return k + "=" + redactedArg
}

// logQuote quotes s when it holds whitespace, a control character or a quote,
// or is empty.
func logQuote(s string) string {
	if s == "" || strings.ContainsFunc(s, func(r rune) bool { return unicode.IsSpace(r) || unicode.IsControl(r) || r == '"' }) {
		return strconv.Quote(s)
	}
	return s
}
