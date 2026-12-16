package cli

import (
	"context"
	"fmt"
	"maps"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/spf13/cobra"

	"github.com/dimipaun/fugaro/internal/infra"
	"github.com/dimipaun/fugaro/internal/safetext"
)

type projectLeaseOptions struct {
	cloud cloudOptions
	json  bool
}

func newProjectLeaseCmd() *cobra.Command {
	var o projectLeaseOptions
	cmd := &cobra.Command{
		Use:   "lease [--json]",
		Short: "Show the update lease: who holds it, how old it is, what it pinned",
		Long: "Print the project's update lease: the holder's host, pid and command, its age\n" +
			"by the storage server's clock, and the generations it pinned. Writes nothing.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return runProjectLease(cmd, &o) },
	}
	cmd.Flags().BoolVar(&o.json, "json", false, "machine-readable output")
	addCloudFlags(cmd, &o.cloud)
	cmd.AddCommand(newProjectLeaseBreakCmd())
	return cmd
}

func newProjectLeaseBreakCmd() *cobra.Command {
	var o projectLeaseOptions
	cmd := &cobra.Command{
		Use:   "break",
		Short: "Delete the update lease, stopping its holder at its next stage",
		Long: "Delete the update lease by the generation read, and name whom it removed. Asks\n" +
			"nothing. Your own terminal's act: refused in a coding agent's session.",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error { return runProjectLeaseBreak(cmd, &o) },
	}
	addCloudFlags(cmd, &o.cloud)
	return cmd
}

// openLeaseStore is the selected project's lease; the bucket may not exist yet.
func openLeaseStore(ctx context.Context, cmd *cobra.Command, o cloudOptions) (string, *infra.UpdateLeaseStore, error) {
	if err := refuseHTTP2Debug(os.Getenv); err != nil {
		return "", nil, err
	}
	_, lc, err := selectProject(ctx, o)
	if err != nil {
		return "", nil, err
	}
	if err := requireManaged(ctx, cmd, lc); err != nil {
		return "", nil, err
	}
	c, err := newInitClients(ctx, lc)
	if err != nil {
		return "", nil, err
	}
	return lc.Name, infra.NewUpdateLeaseStore(c.Storage, infra.StateBucketName("", lc)), nil
}

// inspectLease is the held lease, nil when none or when there is no state bucket.
func inspectLease(ctx context.Context, s *infra.UpdateLeaseStore) (*infra.UpdateLeaseInfo, error) {
	if ok, err := s.BucketExists(ctx); err != nil || !ok {
		return nil, err
	}
	return s.Inspect(ctx)
}

func leaseLine(project string, l *infra.UpdateLeaseInfo) string {
	line := fmt.Sprintf("%s holds the update lease of project %s", safetext.Field(l.Holder.Who()), safetext.Field(project))
	if l.AgeKnown {
		line += fmt.Sprintf(", renewed %s ago", l.Age.Round(time.Second))
	}
	if len(l.Pins) > 0 {
		var pins []string
		for _, d := range slices.Sorted(maps.Keys(l.Pins)) {
			pins = append(pins, fmt.Sprintf("%s=%d", d, l.Pins[d]))
		}
		line += "; pinned " + strings.Join(pins, ", ")
	}
	return line
}

func runProjectLease(cmd *cobra.Command, o *projectLeaseOptions) error {
	ctx := cmd.Context()
	project, s, err := openLeaseStore(ctx, cmd, o.cloud)
	if err != nil {
		return err
	}
	l, err := inspectLease(ctx, s)
	if err != nil {
		return remote(err)
	}
	out := cmd.OutOrStdout()
	if o.json {
		doc := map[string]any{"project": project, "held": l != nil}
		if l != nil {
			doc["host"], doc["pid"], doc["command"] = l.Holder.Host, l.Holder.PID, l.Holder.Command
			doc["generation"], doc["pins"] = l.Generation, l.Pins
			if l.AgeKnown {
				doc["age_seconds"] = int64(l.Age.Seconds())
			}
		}
		return writeJSON(out, doc)
	}
	if l == nil {
		fmt.Fprintf(out, "no update lease is held on project %s\n", safetext.Field(project))
		return nil
	}
	fmt.Fprintln(out, leaseLine(project, l))
	return nil
}

func runProjectLeaseBreak(cmd *cobra.Command, o *projectLeaseOptions) error {
	if err := AgentSessionRefusal(os.Getenv, "nothing was removed: breaking another update's lease is your call, not an agent's"); err != nil {
		return err
	}
	ctx := cmd.Context()
	project, s, err := openLeaseStore(ctx, cmd, o.cloud)
	if err != nil {
		return err
	}
	rep, sink := reporterFor(cmd, "project-lease-break", nil)
	if sink != nil {
		defer func() { _ = sink.Close() }()
	}
	step := rep.Step("lease")
	l, err := inspectLease(ctx, s)
	if err != nil {
		return failStep(rep, step, remote(err))
	}
	if l == nil {
		step.Done("none held")
		rep.Summary()
		return nil
	}
	if err := s.Break(ctx, l); err != nil {
		return failStep(rep, step, remote(err))
	}
	step.Done("removed " + safetext.Field(l.Holder.Who()))
	fmt.Fprintf(cmd.OutOrStdout(), "removed the update lease of project %s held by %s; it stops at its next stage\n", safetext.Field(project), safetext.Field(l.Holder.Who()))
	rep.Summary()
	return nil
}
