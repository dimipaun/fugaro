package cli

import (
	"github.com/dimipaun/fugaro/internal/localcfg"
)

// doctorRepoBoundJobs is doctor's line for each repository this machine's
// config still launches on a per-repository job, naming the shared project job
// that replaces it (M3, R3). The decision is the update nag's own
// (repoBoundJobs, updatewarn.go), so the two surfaces R3 names cannot print
// different replacements for one repository.
//
// The severity is "info" and the class is the actionable one
// (doctorActionableInfoIDs, doctor_render.go): a repository on a per-repository
// job is nothing wrong with the installation — the state is legal until the
// jobs are retired, and doctor must not fail on it with or without --strict
// ("nothing else changes", M3's acceptance). It is work all the same: one
// command moves the repository, and hiding the line would hide it, which is
// why its ID is in the actionable list beside gcp-project-line and
// issues-pending rather than left to the audit class's pointer line.
func doctorRepoBoundJobs(sel localcfg.Selection, lc *localcfg.Config) []doctorCheck {
	if sel.From == "shared config" {
		// A shared config is not this machine's own, and the question is not
		// doctor's to ask of it: localcfg.Shared drops the profiles block from
		// the published file (they travel in the policy node, which is what the
		// launcher reads), so repoBoundJobs would find no profile serving any
		// repository and name a per-repository job for every one of a project
		// whose workflows all run on shared jobs. The line would be false, and
		// its fix cannot be carried out here at all: `fugaro update` refuses to
		// write a shared config (refuseSharedWrite), and the command for this
		// machine is the one doctor's shared-config line already prints.
		return nil
	}
	jobs := repoBoundJobs(lc)
	out := make([]doctorCheck, 0, len(jobs))
	for _, j := range jobs {
		out = append(out, doctorCheck{ID: "repo-bound-jobs", Severity: "info",
			Problem: repoBoundJobLine(j),
			Fix:     "run " + selfCommand() + " update: it writes the default job shape for the repository's provider and deploys the shared job it names"})
	}
	return out
}
