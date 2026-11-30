// Command fugaro is the Fugaro CLI and in-container runner.
package main

import (
	"context"
	"os"
	"os/signal"
	"syscall"

	"github.com/dimipaun/fugaro/internal/cli"
	"github.com/dimipaun/fugaro/internal/fence"
)

func main() {
	quietGoogleSDK()
	// A fence's own entry comes first, before the CLI exists at all: it runs
	// once per repository-controlled process of a run, and everything below
	// this line is a command's own work -- the update check's network call
	// included -- which a fenced child must neither pay for nor be able to
	// reach (internal/fence).
	if fence.IsEntry(os.Args[1:]) {
		os.Exit(fence.Entry(os.Args[2:]))
	}
	// SIGTERM is how Cloud Run asks a task to stop; cancelling the context lets
	// the runner abandon the current stage and still finalize.
	ctx, stop := signalContext()
	// Two argv-boundary rewrites happen before cobra parses anything: a bare
	// --repo (secrets set/ls, budget set/kill/resume), which pflag cannot
	// express as an optional-value string flag without swallowing the
	// `--repo owner/name` form (NormalizeRepoArgs), and a leading
	// -v/--version, which cobra's command resolution would otherwise read as a
	// flag with a value and use to swallow the token after it
	// (NormalizeVersionArgs).
	root := cli.NewRootCmd()
	root.SetArgs(cli.NormalizeArgs(os.Args[1:]))
	cmd, err := root.ExecuteContextC(ctx)
	stop()
	// Before the process can exit: give the background daily update check
	// (internal/cli/updatewarn.go) a short window to finish rather than
	// killing it mid-flight the instant the command's own work is done.
	// Bounded to ~200ms, not its own ~1s FetchTimeout: a command must
	// never visibly wait out a blackholed network just to exit, so a check
	// still running past the bound is abandoned instead (that day's check
	// is lost, not "the command slowed down").
	cli.WaitForUpdateCheck()
	cli.PrintFailure(os.Stderr, err)
	// Not from a PersistentPostRun: cobra skips it when RunE errors, which
	// most command failures do, so the nag is printed here instead,
	// unconditionally, after the command's own output (including the error
	// line just above, if any).
	cli.WarnUpdateAvailable(cmd)
	if err != nil {
		os.Exit(cli.ExitCode(err))
	}
}

// signalContext returns a context cancelled by the first SIGINT or SIGTERM.
// That first signal only cancels the context, so the runner can abandon the
// current stage and still finalize; signal handling is then reset, so a
// second signal gets the default action and force-quits the process.
func signalContext() (context.Context, context.CancelFunc) {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	context.AfterFunc(ctx, stop)
	return ctx, stop
}

// sdkLogEnv makes a Google Cloud Go client built without a logger of its
// own log every request, headers and body, to stderr. Fugaro's own clients
// pass a discarding logger (internal/backend/gcp), but the storage client
// drops it (cloud.google.com/go/storage builds its raw service with only an
// HTTP client), and a secret or a task must never reach stderr because a
// user once exported this for debugging something else.
const sdkLogEnv = "GOOGLE_SDK_GO_LOGGING_LEVEL"

// quietGoogleSDK unsets sdkLogEnv before any client exists; the Go
// clients read it when they are built.
func quietGoogleSDK() { _ = os.Unsetenv(sdkLogEnv) }
