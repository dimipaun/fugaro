package cli

import (
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/rtdb"
	"github.com/dimipaun/fugaro/internal/safetext"
)

var breakerDependencies = []string{
	string(orchestrator.DepGitHub), string(orchestrator.DepBitbucket), string(orchestrator.DepCloudRun),
	string(orchestrator.DepCloudBatch), string(orchestrator.DepDatabase), string(orchestrator.DepCredentialsService),
}

// breakerResetTries bounds the writes of one request: only another reset moves
// the node, so a few reads settle it.
const breakerResetTries = 3

type orchestratorBreakerResetOptions struct {
	cloudOptions
	name string
	json bool
}

// orchestratorBreakerResetDoc is the document `breaker reset --json` prints.
type orchestratorBreakerResetDoc struct {
	Version    int    `json:"version"`
	Kind       string `json:"kind"`
	ID         string `json:"id"`
	Dependency string `json:"dependency"`
}

func newOrchestratorBreakerCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "breaker",
		Short: "Act on the daemon's breakers",
	}
	var o orchestratorBreakerResetOptions
	reset := &cobra.Command{
		Use:   "reset <dependency>",
		Short: "Ask the daemon to probe a breaker again",
		Long: "Ask a running daemon to probe one dependency again at its next cycle,\n" +
			"without waiting out the breaker's cool-off. The dependency is one of\n" +
			strings.Join(breakerDependencies, ", ") + ".\n" +
			"A breaker recovers by itself, so nothing depends on this command.",
		Args: cobra.ExactArgs(1),
		RunE: func(cmd *cobra.Command, args []string) error { return runOrchestratorBreakerReset(cmd, &o, args[0]) },
	}
	addOrchestratorNameFlag(reset, &o.name)
	reset.Flags().BoolVar(&o.json, "json", false, "print machine-readable output")
	addCloudFlags(reset, &o.cloudOptions)
	cmd.AddCommand(reset)
	return cmd
}

func runOrchestratorBreakerReset(cmd *cobra.Command, o *orchestratorBreakerResetOptions, dependency string) error {
	if !slices.Contains(breakerDependencies, dependency) {
		return userErr("no dependency %s: use one of %s", safetext.Field(dependency), strings.Join(breakerDependencies, ", "))
	}
	ctx := cmd.Context()
	t, err := openOrchestrator(ctx, o.cloudOptions, o.name)
	if err != nil {
		return err
	}
	if err := requireOwnBudgetDB(ctx, t.lc, t.db, "nothing was written"); err != nil {
		return err
	}
	w, err := orchestrator.NewHealthWriter(t.db, t.id, t.db.ServerNow)
	if err != nil {
		return userErr("%v", err)
	}
	// Read first, so that a refused read is not reported as a refused write.
	if _, err := orchestrator.ReadHealthReset(ctx, t.db, t.id); err != nil {
		return dbErr(t.lc, err, false)
	}
	for try := 1; ; try++ {
		err = w.RequestReset(ctx, dependency)
		if !errors.Is(err, rtdb.ErrPrecondition) || try == breakerResetTries {
			break
		}
	}
	if err != nil {
		return dbErr(t.lc, err, true)
	}
	if o.json {
		return writeJSON(cmd.OutOrStdout(), orchestratorBreakerResetDoc{
			Version: orchestratorOutputVersion, Kind: "breaker_reset", ID: t.id, Dependency: dependency,
		})
	}
	fmt.Fprintf(cmd.OutOrStdout(), "asked: a running daemon of orchestrator %s probes %s at its next cycle\n",
		safetext.Field(t.id), dependency)
	return nil
}
