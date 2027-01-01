package cli

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/watch"
)

// healthTimeout bounds the whole read: an agent asks this before it hands work
// over, and must not wait on a database that does not answer.
const healthTimeout = 20 * time.Second

// orchestratorAbsent is the state watch shows no line for.
const orchestratorAbsent = "absent"

type orchestratorHealthOptions struct {
	cloudOptions
	name string
	json bool
}

// orchestratorHealthDoc is the document `health --json` prints.
type orchestratorHealthDoc struct {
	Version int    `json:"version"`
	Kind    string `json:"kind"`
	ID      string `json:"id"`
	*watch.JSONOrchestrator
	LastError string `json:"last_error,omitempty"`
	// Switch is the project's orchestrator_enabled, which no state says: a daemon
	// that is switched off still beats.
	Switch string `json:"switch"`
}

func newOrchestratorHealthCmd() *cobra.Command {
	var o orchestratorHealthOptions
	cmd := &cobra.Command{
		Use:   "health",
		Short: "Say whether the orchestrator is healthy",
		Long: "Say whether the project's orchestrator is healthy, degraded, down or\n" +
			"absent, with its open breakers, its last error and the items that need a\n" +
			"person or are blocked. The first three are what fugaro watch shows; absent\n" +
			"means no daemon holds the lease, none ever reported and no item is open.\n" +
			"A daemon the project switched off still beats, so the switch is said beside\n" +
			"the state. It exits 0 whenever it could read, whatever the answer.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, args []string) error { return runOrchestratorHealth(cmd, &o) },
	}
	addOrchestratorNameFlag(cmd, &o.name)
	cmd.Flags().BoolVar(&o.json, "json", false, "print machine-readable output")
	addCloudFlags(cmd, &o.cloudOptions)
	return cmd
}

func runOrchestratorHealth(cmd *cobra.Command, o *orchestratorHealthOptions) error {
	ctx, cancel := context.WithTimeout(cmd.Context(), healthTimeout)
	defer cancel()
	t, err := openOrchestrator(ctx, o.cloudOptions, o.name)
	if err != nil {
		return err
	}
	now, ok := t.db.ServerNow()
	if !ok {
		now = budgetNow().UTC()
	}
	snap, err := watch.ReadOrchestrator(ctx, t.db, t.id, now)
	if err != nil {
		return dbErr(t.lc, err, false)
	}
	snap.ApproveCommand = o.approveCommand(o.name, "", "")
	line := watch.MergeOrchestrator(watch.View{Now: now}, t.lc.Name, &snap).Orchestrator
	doc := orchestratorHealthDoc{Version: orchestratorOutputVersion, Kind: "health", ID: t.id, JSONOrchestrator: line.JSON()}
	if line == nil {
		doc.JSONOrchestrator = &watch.JSONOrchestrator{State: orchestratorAbsent, Detail: "no daemon, no report and no open item"}
	} else {
		doc.LastError = line.LastError
	}
	note := ""
	switch p, _, err := projectPolicyRead(ctx, t.lc); {
	case err != nil:
		doc.Switch = "unknown"
		note = "switch: unknown, the policy could not be read; `fugaro project policy show" + o.flagsGiven() + "` says why"
	case p.OrchestratorOn():
		doc.Switch = "on"
	default:
		doc.Switch = "off"
		note = "switched off: it launches nothing until `fugaro project orchestrator on" + o.flagsGiven() + "`"
	}
	if o.json {
		return writeJSON(cmd.OutOrStdout(), doc)
	}
	w := cmd.OutOrStdout()
	if line == nil {
		fmt.Fprintf(w, "Orchestrator  %s  %s\n", doc.State, doc.Detail)
	} else {
		for _, s := range line.Lines(false) {
			fmt.Fprintln(w, s)
		}
		if doc.LastError != "" && !strings.Contains(doc.Detail, doc.LastError) {
			fmt.Fprintf(w, "last error: %s\n", doc.LastError)
		}
	}
	if note != "" {
		fmt.Fprintln(w, note)
	}
	return nil
}
