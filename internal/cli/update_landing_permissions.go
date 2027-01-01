package cli

import (
	"context"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/dimipaun/fugaro/internal/gitprov"
	"github.com/dimipaun/fugaro/internal/pluginwire"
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
	var gaps, unread []string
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
			unread = append(unread, fmt.Sprintf("GitHub App %s on %s: landing not confirmed, run `%s doctor %s`: %s",
				in.app, pluginwire.Printable(in.owner), selfCommand(), checkGitHubAppFlag, problem))
		}
	}
	slices.Sort(gaps)
	slices.Sort(unread)
	if !e.drawsSummary() {
		for _, line := range append(gaps, unread...) {
			fmt.Fprintln(r.screen(), cappedLine(line))
		}
		return
	}
	for _, line := range gaps {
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
