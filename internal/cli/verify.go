package cli

import (
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/verify"
)

func newVerifyCmd() *cobra.Command {
	var rerun, final bool
	var shard string
	cmd := &cobra.Command{
		Use:       "verify build|test|lint",
		Short:     "Run and record this repository's build, test or lint command (inside a Fugaro run)",
		Args:      cobra.MatchAll(cobra.ExactArgs(1), cobra.OnlyValidArgs),
		ValidArgs: []string{string(verify.KindBuild), string(verify.KindTest), string(verify.KindLint)},
		RunE: func(cmd *cobra.Command, args []string) error {
			if sock := os.Getenv(verify.SocketEnv); sock != "" {
				return verifyRemote(cmd, sock, verify.Request{Kind: verify.Kind(args[0]), Rerun: rerun, Final: final, Shard: shardPick(shard)})
			}
			stateDir := os.Getenv("FUGARO_STATE_DIR")
			if stateDir == "" {
				return errors.New("FUGARO_STATE_DIR is not set: `fugaro verify` only works inside a Fugaro run")
			}
			rec, err := verify.Run(cmd.Context(), verify.Options{
				StateDir: stateDir, Kind: verify.Kind(args[0]), Rerun: rerun, Final: final,
				Pick:   shardPick(shard),
				Stdout: cmd.OutOrStdout(), Stderr: cmd.ErrOrStderr(),
			})
			if err != nil {
				return err
			}
			fmt.Fprintln(cmd.ErrOrStderr(), rec.Summary())
			if !rec.Good() {
				return &ExitError{Code: ExitUserError, Err: errors.New("verification failed")}
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&rerun, "rerun-failed", false, "rerun only the tests that failed in the previous test run, to detect flaky tests")
	cmd.Flags().BoolVar(&final, "final", false, "the run's last test verify: measure the whole change against the base branch even after an earlier failure, not just the change since the last passing verify")
	cmd.Flags().StringVar(&shard, "shard", "", "narrow an intermediate test or build verify to these shards (comma-separated names) of a sharded workflow")
	return cmd
}

// shardPick splits --shard's comma-separated names and drops blanks: an agent
// writing `--shard cli, sync` means the pick `cli,sync`, and a blank name is no
// shard. An empty value is no pick at all, so verify.Run makes its own
// selection.
func shardPick(s string) []string {
	var pick []string
	for _, n := range strings.Split(s, ",") {
		if n = strings.TrimSpace(n); n != "" {
			pick = append(pick, n)
		}
	}
	return pick
}

// verifyRemote asks the runner to run the verify and exits as the in-process
// path does.
func verifyRemote(cmd *cobra.Command, socket string, req verify.Request) error {
	resp, err := verify.RunRemote(cmd.Context(), socket, req)
	if err != nil {
		return err
	}
	fmt.Fprint(cmd.OutOrStdout(), resp.Output)
	fmt.Fprintln(cmd.ErrOrStderr(), resp.Summary)
	if !resp.Passed {
		return &ExitError{Code: ExitUserError, Err: errors.New("verification failed")}
	}
	return nil
}
