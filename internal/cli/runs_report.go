package cli

import (
	"encoding/json"
	"fmt"
	"io"
	"time"

	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/runview"
)

// lsReport is --report's block: a batch's runs by what a person does next.
// It sits beside the rows, never instead of them, and only --report writes it.
type lsReport struct {
	Batch          string        `json:"batch"`
	Running        []lsReportRun `json:"running"`
	Passed         []lsReportRun `json:"passed"`
	NeedsAttention []lsReportRun `json:"needs_attention"`
}

type lsReportRun struct {
	Run     string `json:"run"`    // the short ID the listing shows
	RunID   string `json:"run_id"` // the full ID, for a command
	Repo    string `json:"repo"`
	State   string `json:"state"` // the run's own status word
	PR      int    `json:"pr,omitempty"`
	PRState string `json:"pr_state,omitempty"`
}

// reportRows groups rows by the pull request state markPRStates already
// derived, so the report holds no second definition of ready or stalled.
func reportRows(batch string, rows []runview.Row) *lsReport {
	rep := &lsReport{Batch: batch, Running: []lsReportRun{}, Passed: []lsReportRun{}, NeedsAttention: []lsReportRun{}}
	ends := runEndings(rows)
	for _, r := range rows {
		e := lsReportRun{Run: ends[rowRef(r)], RunID: r.RunID, Repo: r.Repo, State: r.Status, PR: r.PR, PRState: r.PRState}
		switch {
		case !r.Settled, r.Status == string(runstore.StatusPaused) && r.PRState == "", r.PRState == prStateLive, r.PRState == prStatePaused:
			rep.Running = append(rep.Running, e)
		case r.PRState == prStateReady:
			rep.Passed = append(rep.Passed, e)
		default:
			rep.NeedsAttention = append(rep.NeedsAttention, e)
		}
	}
	return rep
}

func printReport(w io.Writer, rep *lsReport, since string) {
	if len(rep.Running)+len(rep.Passed)+len(rep.NeedsAttention) == 0 {
		if since != "0" {
			fmt.Fprintf(w, "no runs in batch %s in the last %s; --since 0 for all\n", rep.Batch, since)
			return
		}
		fmt.Fprintf(w, "no runs in batch %s\n", rep.Batch)
		return
	}
	for _, g := range []struct {
		name string
		runs []lsReportRun
	}{{"running", rep.Running}, {"passed", rep.Passed}, {"needs attention", rep.NeedsAttention}} {
		if len(g.runs) == 0 {
			continue
		}
		fmt.Fprintf(w, "%s (%d)\n", g.name, len(g.runs))
		for _, e := range g.runs {
			pr := ""
			if e.PR != 0 {
				pr = fmt.Sprintf("  #%d", e.PR)
				if g.name == "needs attention" && e.PRState != "" {
					pr += " " + e.PRState
				}
			}
			fmt.Fprintf(w, "  %s  %s  %s%s\n", e.Run, e.Repo, e.State, pr)
		}
	}
}

func printReportDoc(w io.Writer, project string, read lsRead, warns []string, holds lsHolds, now time.Time, batch, since string, asJSON bool) error {
	rep := reportRows(batch, read.rows)
	if asJSON {
		enc := json.NewEncoder(w)
		enc.SetIndent("", "  ")
		return enc.Encode(lsDoc{Project: project, Runs: read.rows, Totals: read.tot, Report: rep, Holds: holds.doc(now), Warnings: warns})
	}
	for _, line := range warns {
		fmt.Fprintln(w, line)
	}
	holds.print(w, now)
	printReport(w, rep, since)
	return nil
}
