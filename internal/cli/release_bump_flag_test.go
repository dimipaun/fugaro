package cli

//fugaro:labels followup

import (
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/dimipaun/fugaro/internal/runstore"
	"github.com/dimipaun/fugaro/internal/task"
)

var secondInput = task.PublicationInput{Name: "lib-extra", Version: "2.0.0-rc.1", Run: upID, Repo: "acme/lib", PR: 4}

// releaseBumpFixture seeds PR 7, whose one run took inputs and recorded bumped.
func releaseBumpFixture(t *testing.T, inputs []task.PublicationInput, bumped ...runstore.Bump) *launchBudgetFixture {
	t.Helper()
	f := contextLaunchFixture(t)
	publishAllowOnly(t, f, "github/acme/*")
	repoConfigWithPublications(t)
	root := firstRunSpec(rootID)
	root.PublicationInputs, root.Title = inputs, "Add x"
	seedSpec(t, f.cloudFixture, root, false)
	seedTitleAwareImage(t, f.cloudFixture)
	rec := prRecord(rootID, "", 7, 1)
	rec.StartedAt = time.Now().Add(-72 * time.Hour)
	rec.Bumped = bumped
	writeRecord(t, f.cloudFixture, rootID, rec)
	return f
}

func bumpArgs(extra ...string) []string {
	return append([]string{"run", "--repo", "acme/app", "--pr", "7", "--run-id", fuID}, extra...)
}

func TestReleaseBumpFlagTask(t *testing.T) {
	f := releaseBumpFixture(t, []task.PublicationInput{pinnedInput, secondInput})
	// Both inputs share one upstream, which --context names too: one entry.
	if _, _, err := execute(t, bumpArgs("--release-bump", "lib-extra", "--release-bump", "lib", "--context", "Acme/Lib")...); err != nil {
		t.Fatal(err)
	}
	got := readSpec(t, f.cloudFixture, fuID)
	if !slices.Equal(got.ReleaseBump, []task.ReleaseBump{{Name: "lib"}, {Name: "lib-extra"}}) ||
		!slices.Equal(got.ContextRepos, []string{"acme/lib"}) ||
		!slices.Equal(got.PublicationInputs, []task.PublicationInput{pinnedInput, secondInput}) ||
		got.Title != "Add x" || got.Task != "" || got.PR != 7 {
		t.Fatalf("task = %+v", got)
	}
}

func TestReleaseBumpFlagRefusals(t *testing.T) {
	bumped := runstore.Bump{Name: "lib", From: "1.2.3-rc.1", To: "1.2.3", By: runstore.BumpByReleased}
	dropped := runstore.Bump{Name: "lib", From: "1.2.3-rc.1", By: runstore.BumpByAgent}
	noPR := pinnedInput
	noPR.PR = 0
	full := []string{"--release-bump", "lib"}
	for _, r := range []string{"a", "b", "c", "d", "e"} {
		full = append(full, "--context", "acme/"+r)
	}
	for name, c := range map[string]struct {
		input  task.PublicationInput
		bumped []runstore.Bump
		args   []string
		want   string
	}{
		"no pr":            {pinnedInput, nil, []string{"run", "--repo", "acme/app", "--release-bump", "lib", "x"}, "needs --pr"},
		"brief":            {pinnedInput, nil, bumpArgs("--release-bump", "lib", "also x"), "takes no brief"},
		"publication-from": {pinnedInput, nil, bumpArgs("--release-bump", "lib", "--publication-from", upID+":lib"), "drop --publication-from"},
		"review recipe":    {pinnedInput, nil, bumpArgs("--release-bump", "lib", "--recipe", "review-only"), "reviews a pull request"},
		"no such input":    {pinnedInput, nil, bumpArgs("--release-bump", "other"), "no publication input"},
		"bumped":           {pinnedInput, []runstore.Bump{bumped}, bumpArgs("--release-bump", "lib"), "nothing to bump"},
		"bumped, no to":    {pinnedInput, []runstore.Bump{dropped}, bumpArgs("--release-bump", "lib"), "nothing to bump"},
		"no upstream pr":   {noPR, nil, bumpArgs("--release-bump", "lib"), "nothing to bump"},
		"context ref":      {pinnedInput, nil, bumpArgs("--release-bump", "lib", "--context", "acme/lib@main"), "drop the @"},
		"sixth context":    {pinnedInput, nil, bumpArgs(full...), "at most 5"},
		"retry":            {pinnedInput, nil, []string{"run", "--retry", rootID, "--release-bump", "lib"}, "takes no --release-bump"},
	} {
		t.Run(name, func(t *testing.T) {
			f := releaseBumpFixture(t, []task.PublicationInput{c.input}, c.bumped...)
			wantRefused(t, f.cloudFixture, c.want, c.args...)
		})
	}
}

func TestReleaseBumpFlagRepeat(t *testing.T) {
	f := releaseBumpFixture(t, []task.PublicationInput{pinnedInput, secondInput})
	args := bumpArgs("--release-bump", "lib", "--context", "acme/other")
	for range 2 {
		if _, _, err := execute(t, args...); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := execute(t, bumpArgs("--release-bump", "lib")...); err != nil {
		t.Fatal(err)
	}
	if got := readSpec(t, f.cloudFixture, fuID).ContextRepos; !slices.Equal(got, []string{"acme/other", "acme/lib"}) {
		t.Fatalf("context = %v", got)
	}
	if _, _, err := execute(t, bumpArgs("--release-bump", "lib-extra")...); err == nil || !strings.Contains(err.Error(), "different task") {
		t.Fatalf("err = %v", err)
	}
}

func TestReleaseBumpFlagUpstreamNotAdmitted(t *testing.T) {
	f := releaseBumpFixture(t, []task.PublicationInput{pinnedInput})
	publishAllowOnly(t, f, "github/acme/app")
	wantRefused(t, f.cloudFixture, "project repos add github/acme/lib", bumpArgs("--release-bump", "lib")...)
}
