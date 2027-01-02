package cli

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/orchestrator"
	"github.com/dimipaun/fugaro/internal/pluginwire"
	"github.com/dimipaun/fugaro/internal/projectpolicy"
)

const landingPermissionsStep = "Checking the GitHub App's permissions"

// nameLandingPermissions says what landing needs that a GitHub App does not
// hold: only its owner can grant it, on GitHub. It changes nothing and never
// fails the update.
func (e *initEngine) nameLandingPermissions(ctx context.Context) {
	r, o := e.r, e.r.o
	if o.doorName() != updateDoor.name || o.planOnly || e.lc == nil || configuredCredentialsServiceURL(e.lc) == "" {
		return
	}
	if agentMarker(os.Getenv, r.stdinTerminal()) != "" && !r.gateUnderway() {
		return
	}
	// Fakes (tests, emulators) stand for no deployed service.
	if fakeEndpointsOnGS(e.lc, e.lc.BucketURL()) {
		return
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	// GitHub grants permissions to an App per owner, so one repository answers
	// for all of its owner's.
	type installation struct{ app, owner string }
	repos := map[installation][]string{}
	for name, repo := range e.lc.Repos {
		if owner, _, ok := gitprov.SplitRepo(name); ok && repo.Provider == gitprov.KindGitHub && repo.GitHubAppID != "" {
			in := installation{repo.GitHubAppID, strings.ToLower(owner)}
			repos[in] = append(repos[in], name)
		}
	}
	var gaps, unread, todo []string
	for in, names := range repos {
		slices.Sort(names)
		gap, problem := "", ""
		for _, name := range names {
			c := checkGitHubApp(ctx, e.lc, name, in.app)
			if len(c.LandingGaps) > 0 {
				gap = landingPermissionsLine(in.app, in.owner, c.LandingGaps)
				break
			}
			if c.Verdict == appFine {
				problem = ""
				break
			}
			if problem == "" {
				problem = c.Problem
			}
		}
		if gap != "" {
			gaps = append(gaps, gap)
		} else if problem != "" {
			// The command comes first, so a cut takes the reason and not the fix.
			act := fmt.Sprintf("GitHub App %s on %s: landing not confirmed, run `%s doctor %s`",
				in.app, pluginwire.Printable(in.owner), selfCommand(), checkGitHubAppFlag)
			todo, unread = append(todo, act), append(unread, act+": "+problem)
		}
	}
	slices.Sort(gaps)
	slices.Sort(unread)
	slices.Sort(todo)
	if !e.drawsSummary() {
		for _, line := range append(gaps, unread...) {
			fmt.Fprintln(r.screen(), cappedLine(line))
		}
		return
	}
	// A tail step's own lines go to the log alone, so an act of the owner is owed.
	for _, line := range append(slices.Clone(gaps), todo...) {
		r.owe(line)
	}
	for _, line := range append(gaps, unread...) {
		fmt.Fprintln(r.stageDetail(), line)
	}
}

// landingPermissionsLine fits 140 characters for the longest owner GitHub allows.
func landingPermissionsLine(app, owner string, gaps []string) string {
	return fmt.Sprintf("GitHub App %s on %s: to land, add read of %s and accept it", app, pluginwire.Printable(owner),
		strings.ReplaceAll(strings.Join(gaps, ", "), ": Read", ""))
}

// nameLandingDefault says that the daemon lands by itself on an installation
// that never said whether it may, and how to keep it off. It says so until the
// node holds an answer, and only where the daemon can land: it is not switched
// off, and the state is at the version that carries a landing.
func (e *initEngine) nameLandingDefault(ctx context.Context) {
	r, o := e.r, e.r.o
	if o.doorName() != updateDoor.name || o.planOnly || e.lc == nil || e.lc.Budget == nil || e.lc.Budget.RTDBURL == "" {
		return
	}
	db, err := newBudgetClient(ctx, e.lc.Budget.RTDBURL, e.lc.Endpoints.NoAuth)
	if err != nil {
		return
	}
	// The node as this run left it: what was read earlier is from before its publish.
	p, _, err := projectpolicy.Read(ctx, db)
	var raised int
	if err != nil || p == nil || p.LandingPolicy != "" || !p.OrchestratorOn() {
		return
	}
	if _, err := db.Get(ctx, orchestrator.RaisedPath, &raised); err != nil || raised < 10 {
		return
	}
	line := "Ready pull requests now land by themselves. To keep landing by hand: `" + selfCommand() + " settings set landing_policy manual`"
	if mine := e.lc.LandingPolicy; mine != "" && projectpolicy.DefaultLandingPolicy.Looser(mine) {
		line = fmt.Sprintf("landing_policy: %s is in your file only, so ready pull requests land by themselves: run `%s project policy publish`", mine, selfCommand())
	}
	if !e.drawsSummary() {
		fmt.Fprintln(r.screen(), line)
		return
	}
	r.owe(line)
	fmt.Fprintln(r.stageDetail(), line)
}
